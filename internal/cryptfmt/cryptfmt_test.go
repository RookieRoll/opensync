package cryptfmt_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"taosync/internal/cryptfmt"
)

// fixtureRoot holds the frozen interoperability evidence. meta.json and files/
// are produced by the frozen Python codec (testdata/cryptfmt/regenerate.py),
// go/meta.json and go/files/ by TestWriteGoFixtures.
const fixtureRoot = "../../testdata/cryptfmt"

type nameFixture struct {
	Plain    string  `json:"plain"`
	Bytes    int     `json:"bytes"`
	Physical string  `json:"physical"`
	Record   *string `json:"record,omitempty"`
}

type fileFixture struct {
	Size       int    `json:"size"`
	Path       string `json:"path"`
	CipherSize int    `json:"cipher_size"`
	PlainSHA   string `json:"plain_sha"`
}

type fixtureSet struct {
	Passphrase string        `json:"passphrase"`
	Names      []nameFixture `json:"names"`
	Files      []fileFixture `json:"files"`
}

var (
	cipherOnce sync.Once
	shared     *cryptfmt.Cipher
	cipherErr  error
	fixtures   *fixtureSet
)

func loadFixtureSet(t *testing.T, path string) *fixtureSet {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixtureRoot, path))
	if err != nil {
		t.Fatalf("fixture %s: %v", path, err)
	}
	set := &fixtureSet{}
	if err := json.Unmarshal(raw, set); err != nil {
		t.Fatalf("fixture %s: %v", path, err)
	}
	if set.Passphrase == "" || len(set.Names) == 0 || len(set.Files) == 0 {
		t.Fatalf("fixture %s is incomplete", path)
	}
	return set
}

func loadFixtures(t *testing.T) *fixtureSet {
	t.Helper()
	if fixtures == nil {
		fixtures = loadFixtureSet(t, "meta.json")
	}
	return fixtures
}

func testCipher(t *testing.T) *cryptfmt.Cipher {
	t.Helper()
	set := loadFixtures(t)
	cipherOnce.Do(func() {
		// scrypt N=2^17 needs ~134 MiB, so derive once for the whole package.
		shared, cipherErr = cryptfmt.New(set.Passphrase)
	})
	if cipherErr != nil {
		t.Fatalf("derive keys: %v", cipherErr)
	}
	return shared
}

func payload(size int64, seed uint32) []byte {
	out := make([]byte, 0, size+4)
	value := seed
	for int64(len(out)) < size {
		value = value*1103515245 + 12345
		out = append(out, byte(value>>24), byte(value>>16), byte(value>>8), byte(value))
	}
	return out[:size]
}

func readCiphertext(t *testing.T, relative string) []byte {
	t.Helper()
	blob, err := os.ReadFile(filepath.Join(fixtureRoot, relative))
	if err != nil {
		t.Fatalf("ciphertext %s: %v", relative, err)
	}
	return blob
}

func TestEncryptedSizesMatchFrozenFixtures(t *testing.T) {
	for _, row := range loadFixtures(t).Files {
		want := int64(row.Size) + int64(cryptfmt.HeaderSize)
		records := (int64(row.Size) + cryptfmt.ChunkSize - 1) / cryptfmt.ChunkSize
		if records < 1 {
			records = 1
		}
		want += records * cryptfmt.TagSize
		if row.CipherSize != 0 && int64(row.CipherSize) != want {
			t.Fatalf("fixture %d declares %d bytes, layout predicts %d", row.Size, row.CipherSize, want)
		}
		got, err := cryptfmt.EncryptedSize(int64(row.Size))
		if err != nil || got != want {
			t.Fatalf("EncryptedSize(%d) = %d, %v; want %d", row.Size, got, err, want)
		}
		if int64(len(readCiphertext(t, row.Path))) != want {
			t.Fatalf("fixture %d has a different on-disk length", row.Size)
		}
	}
	if _, err := cryptfmt.DecryptedSize(int64(cryptfmt.HeaderSize)); err == nil {
		t.Fatal("header-only stream must be rejected")
	}
	if got, err := cryptfmt.DecryptedSize(int64(cryptfmt.HeaderSize + cryptfmt.TagSize)); err != nil || got != 0 {
		t.Fatalf("empty record size = %d, %v", got, err)
	}
	if _, err := cryptfmt.DecryptedSize(int64(cryptfmt.HeaderSize + cryptfmt.TagSize/2)); err == nil {
		t.Fatal("short body must be rejected")
	}
}

func TestGoDecodesFrozenPythonNames(t *testing.T) {
	cipher := testCipher(t)
	for _, row := range loadFixtures(t).Names {
		physical, record, err := cipher.StorageName(row.Plain)
		if err != nil {
			t.Fatalf("StorageName(%q): %v", row.Plain, err)
		}
		if physical != row.Physical {
			t.Fatalf("StorageName(%q) = %s, want %s", row.Plain, physical, row.Physical)
		}
		if row.Bytes != len(row.Plain) {
			t.Fatalf("fixture byte length for %q is stale", row.Plain)
		}
		if row.Record == nil {
			if record != nil {
				t.Fatalf("StorageName(%q) returned an unexpected record", row.Plain)
			}
			got, err := cipher.DecodeName(row.Physical)
			if err != nil || got != row.Plain {
				t.Fatalf("DecodeName(%s) = %q, %v", row.Physical, got, err)
			}
			upper := strings.ToUpper(row.Physical)
			if got, err := cipher.DecodeName(upper); err != nil || got != row.Plain {
				t.Fatalf("DecodeName(uppercase) = %q, %v", got, err)
			}
			continue
		}
		want, err := base64.StdEncoding.DecodeString(*row.Record)
		if err != nil {
			t.Fatalf("fixture record: %v", err)
		}
		if !bytes.Equal(record, want) {
			t.Fatalf("record for %q differs from python", row.Plain)
		}
		got, err := cipher.DecodeRecord(row.Physical, want)
		if err != nil || got != row.Plain {
			t.Fatalf("DecodeRecord(%s) = %q, %v", row.Physical, got, err)
		}
		if _, err := cipher.DecodeName(row.Physical); err == nil {
			t.Fatalf("long name %s must not decode inline", row.Physical)
		}
	}
}

func TestGoReadsFrozenPythonCiphertext(t *testing.T) {
	cipher := testCipher(t)
	for _, row := range loadFixtures(t).Files {
		blob := readCiphertext(t, row.Path)
		if got, err := cryptfmt.DecryptedSize(int64(len(blob))); err != nil || got != int64(row.Size) {
			t.Fatalf("DecryptedSize(%d) = %d, %v; want %d", len(blob), got, err, row.Size)
		}
		var out bytes.Buffer
		if err := cryptfmt.DecryptStream(context.Background(), cipher, &out, bytes.NewReader(blob)); err != nil {
			t.Fatalf("decrypt %d byte fixture: %v", row.Size, err)
		}
		sum := sha256.Sum256(out.Bytes())
		if got := hex.EncodeToString(sum[:]); got != row.PlainSHA {
			t.Fatalf("plaintext sha for %d bytes = %s, want %s", row.Size, got, row.PlainSHA)
		}
		if out.Len() != row.Size {
			t.Fatalf("plaintext length = %d, want %d", out.Len(), row.Size)
		}
		if int64(out.Len()) > 0 && !bytes.Equal(out.Bytes(), payload(int64(row.Size), uint32(row.Size)+7)) {
			t.Fatalf("plaintext for %d bytes differs from the shared generator", row.Size)
		}
	}
}

func TestGoReadsCommittedGoArtifacts(t *testing.T) {
	// The Go-written fixtures are produced by TestWriteGoFixtures and verified by
	// the Python peer inside testdata/cryptfmt/regenerate.py. Reading them here
	// keeps the committed evidence honest: a stale or corrupt artifact fails.
	set := loadFixtureSet(t, filepath.Join("go", "meta.json"))
	cipher := testCipher(t)
	if set.Passphrase != loadFixtures(t).Passphrase {
		t.Fatal("go fixtures use a different passphrase")
	}
	for _, row := range set.Names {
		physical, record, err := cipher.StorageName(row.Plain)
		if err != nil || physical != row.Physical {
			t.Fatalf("go fixture name %q = %s, %v", row.Plain, physical, err)
		}
		if row.Record == nil {
			continue
		}
		side, err := base64.StdEncoding.DecodeString(*row.Record)
		if err != nil || !bytes.Equal(side, record) {
			t.Fatalf("go fixture record for %q differs", row.Plain)
		}
	}
	for _, row := range set.Files {
		blob, err := os.ReadFile(filepath.Join(fixtureRoot, "go", row.Path))
		if err != nil {
			t.Fatalf("go artifact %s: %v", row.Path, err)
		}
		var out bytes.Buffer
		if err := cryptfmt.DecryptStream(context.Background(), cipher, &out, bytes.NewReader(blob)); err != nil {
			t.Fatalf("decrypt go artifact %d: %v", row.Size, err)
		}
		sum := sha256.Sum256(out.Bytes())
		if hex.EncodeToString(sum[:]) != row.PlainSHA {
			t.Fatalf("go artifact %d plaintext mismatch", row.Size)
		}
	}
}

func TestRoundTripBoundaries(t *testing.T) {
	cipher := testCipher(t)
	for _, size := range []int64{0, 1, 15, 65535, 65536, 65537, 131072, 131073, 200000} {
		data := payload(size, uint32(size)+7)
		sizeCopy := size
		var blob bytes.Buffer
		if err := cryptfmt.EncryptStream(context.Background(), cipher, &blob, bytes.NewReader(data), &sizeCopy); err != nil {
			t.Fatalf("encrypt %d: %v", size, err)
		}
		want, err := cryptfmt.EncryptedSize(size)
		if err != nil || int64(blob.Len()) != want {
			t.Fatalf("ciphertext length for %d = %d, want %d (%v)", size, blob.Len(), want, err)
		}
		if size > 0 {
			if got, err := cryptfmt.DecryptedSize(int64(blob.Len())); err != nil || got != size {
				t.Fatalf("DecryptedSize for %d = %d, %v", size, got, err)
			}
		}
		var out bytes.Buffer
		if err := cryptfmt.DecryptStream(context.Background(), cipher, &out, bytes.NewReader(blob.Bytes())); err != nil {
			t.Fatalf("decrypt %d: %v", size, err)
		}
		if !bytes.Equal(out.Bytes(), data) {
			t.Fatalf("round trip mismatch at %d bytes", size)
		}
	}
}

func TestEncryptReaderIsBounded(t *testing.T) {
	cipher := testCipher(t)
	size := int64(200000)
	reader, err := cryptfmt.NewEncryptReader(context.Background(), cipher, bytes.NewReader(payload(size, 3)), &size)
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	if got, ok := reader.Size(); !ok || got != 37+size+4*16 {
		t.Fatalf("Size() = %d, %v", got, ok)
	}
	buffer := make([]byte, 1<<20)
	for {
		n, err := reader.Read(buffer)
		if n > cryptfmt.ChunkSize {
			t.Fatalf("read returned %d bytes, want <= %d", n, cryptfmt.ChunkSize)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read: %v", err)
		}
	}
}

func TestDeclaredSizeMismatch(t *testing.T) {
	cipher := testCipher(t)
	data := payload(1000, 11)
	declared := int64(999)
	if err := cryptfmt.EncryptStream(context.Background(), cipher, io.Discard, bytes.NewReader(data), &declared); err == nil {
		t.Fatal("short source must fail")
	}
	declared = int64(1001)
	if err := cryptfmt.EncryptStream(context.Background(), cipher, io.Discard, bytes.NewReader(data), &declared); err == nil {
		t.Fatal("truncated source must fail")
	}
}

func TestDecryptFailures(t *testing.T) {
	cipher := testCipher(t)
	data := payload(100000, 5)
	var blob bytes.Buffer
	if err := cryptfmt.EncryptStream(context.Background(), cipher, &blob, bytes.NewReader(data), nil); err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	sealed := blob.Bytes()

	other, err := cryptfmt.New("other passphrase")
	if err != nil {
		t.Fatalf("other cipher: %v", err)
	}
	if err := cryptfmt.DecryptStream(context.Background(), other, io.Discard, bytes.NewReader(sealed)); err == nil {
		t.Fatal("wrong key must fail")
	}

	corrupt := append([]byte(nil), sealed...)
	corrupt[len(corrupt)-1] ^= 0xff
	if err := cryptfmt.DecryptStream(context.Background(), cipher, io.Discard, bytes.NewReader(corrupt)); !errors.Is(err, cryptfmt.ErrInvalidBackupData) {
		t.Fatalf("corrupt final record error = %v", err)
	}

	truncated := sealed[:len(sealed)-cryptfmt.TagSize]
	if err := cryptfmt.DecryptStream(context.Background(), cipher, io.Discard, bytes.NewReader(truncated)); !errors.Is(err, cryptfmt.ErrInvalidBackupData) {
		t.Fatalf("missing final record error = %v", err)
	}

	headerOnly := sealed[:cryptfmt.HeaderSize]
	if err := cryptfmt.DecryptStream(context.Background(), cipher, io.Discard, bytes.NewReader(headerOnly)); !errors.Is(err, cryptfmt.ErrInvalidBackupData) {
		t.Fatalf("header-only error = %v", err)
	}

	badMagic := append([]byte(nil), sealed...)
	badMagic[0] = 'X'
	if err := cryptfmt.DecryptStream(context.Background(), cipher, io.Discard, bytes.NewReader(badMagic)); !errors.Is(err, cryptfmt.ErrInvalidBackupData) {
		t.Fatalf("bad magic error = %v", err)
	}

	prefix := sealed[:cryptfmt.OwnershipPrefixSize]
	if err := cipher.AuthenticatePrefix(prefix); err != nil {
		t.Fatalf("authenticate prefix: %v", err)
	}
	if err := other.AuthenticatePrefix(prefix); err == nil {
		t.Fatal("foreign key must fail prefix authentication")
	}
}

func TestNameValidation(t *testing.T) {
	cipher := testCipher(t)
	for _, name := range []string{"", ".", "..", "a/b", "a\\b", "bad\x01name"} {
		if _, _, err := cipher.StorageName(name); err == nil {
			t.Fatalf("StorageName(%q) must fail", name)
		}
	}
	if _, err := cipher.DecodeName("plain.txt"); !errors.Is(err, cryptfmt.ErrForeignBackupName) {
		t.Fatalf("foreign name error = %v", err)
	}
	if _, err := cipher.DecodeName("tsb-1-notbase32"); !errors.Is(err, cryptfmt.ErrInvalidBackupName) {
		t.Fatalf("invalid name error = %v", err)
	}
	physical, record, err := cipher.StorageName(strings.Repeat("d", 5000))
	if err == nil {
		t.Fatalf("over-long name must fail, got %s %d", physical, len(record))
	}
	var namespace *cryptfmt.NamespaceError
	if !errors.As(err, &namespace) || namespace.Key != cryptfmt.KeyNameTooLong {
		t.Fatalf("over-long name error = %v", err)
	}
	short, _, err := cipher.StorageName(strings.Repeat("a", 139))
	if err != nil || len(short) > cryptfmt.MaxEncodedName {
		t.Fatalf("139-byte name = %d bytes, %v", len(short), err)
	}
	if _, _, err := cipher.StorageName(strings.Repeat("a", 160)); err != nil {
		t.Fatalf("160-byte name: %v", err)
	}
}

// TestWriteGoFixtures rewrites the Go artifacts the Python peer verifies. Run it
// through testdata/cryptfmt/regenerate.py (or with W4_WRITE_GO_FIXTURES=1).
func TestWriteGoFixtures(t *testing.T) {
	if os.Getenv("W4_WRITE_GO_FIXTURES") != "1" {
		t.Skip("set W4_WRITE_GO_FIXTURES=1 or run testdata/cryptfmt/regenerate.py")
	}
	cipher := testCipher(t)
	set := loadFixtures(t)
	root := filepath.Join(fixtureRoot, "go")
	if err := os.MkdirAll(filepath.Join(root, "files"), 0o777); err != nil {
		t.Fatalf("create go fixture directory: %v", err)
	}
	names := []nameFixture{}
	for _, plain := range []string{"go-short.txt", strings.Repeat("q", 139), strings.Repeat("r", 200), "go-文件-名字.txt"} {
		physical, record, err := cipher.StorageName(plain)
		if err != nil {
			t.Fatalf("storage name %q: %v", plain, err)
		}
		row := nameFixture{Plain: plain, Bytes: len(plain), Physical: physical}
		if record != nil {
			encoded := base64.StdEncoding.EncodeToString(record)
			row.Record = &encoded
		}
		names = append(names, row)
	}
	files := []fileFixture{}
	for _, size := range []int64{0, 1, 65536, 65537, 131073} {
		data := payload(size, uint32(size)+7)
		var blob bytes.Buffer
		if err := cryptfmt.EncryptStream(context.Background(), cipher, &blob, bytes.NewReader(data), &size); err != nil {
			t.Fatalf("encrypt %d: %v", size, err)
		}
		relative := "files/" + strconv.FormatInt(size, 10) + ".tsbk"
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(relative)), blob.Bytes(), 0o644); err != nil {
			t.Fatalf("write go artifact: %v", err)
		}
		sum := sha256.Sum256(data)
		files = append(files, fileFixture{
			Size:       int(size),
			Path:       relative,
			CipherSize: blob.Len(),
			PlainSHA:   hex.EncodeToString(sum[:]),
		})
	}
	manifest := fixtureSet{Passphrase: set.Passphrase, Names: names, Files: files}
	raw, err := json.MarshalIndent(manifest, "", " ")
	if err != nil {
		t.Fatalf("marshal go manifest: %v", err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(filepath.Join(root, "meta.json"), raw, 0o644); err != nil {
		t.Fatalf("write go manifest: %v", err)
	}
}

