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
	"strings"
	"sync"
	"testing"

	"taosync/internal/cryptfmt"
)

type nameFixture struct {
	Plain    string  `json:"plain"`
	Bytes    int     `json:"bytes"`
	Physical string  `json:"physical"`
	Record   *string `json:"record"`
}

type fileFixture struct {
	Size     int    `json:"size"`
	PlainSHA string `json:"plain_sha"`
	CipherSHA string `json:"cipher_sha"`
	Cipher   string `json:"cipher_b64"`
}

type fixtureSet struct {
	Passphrase string            `json:"passphrase"`
	Names      []nameFixture     `json:"names"`
	Files      []fileFixture     `json:"files"`
	Sizes      map[string]int64  `json:"sizes"`
}

var (
	cipherOnce sync.Once
	shared     *cryptfmt.Cipher
	cipherErr  error
	fixtures   *fixtureSet
)

func loadFixtures(t *testing.T) *fixtureSet {
	t.Helper()
	if fixtures != nil {
		return fixtures
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "cryptfmt", "python-v1.json"))
	if err != nil {
		t.Skipf("python fixtures unavailable: %v", err)
	}
	set := &fixtureSet{}
	if err := json.Unmarshal(raw, set); err != nil {
		t.Fatalf("fixtures: %v", err)
	}
	fixtures = set
	return set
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

func TestEncryptedSizesMatchPython(t *testing.T) {
	set := loadFixtures(t)
	for raw, want := range set.Sizes {
		var size int64
		if _, err := fmtSscan(raw, &size); err != nil {
			t.Fatalf("bad fixture size %q", raw)
		}
		got, err := cryptfmt.EncryptedSize(size)
		if err != nil {
			t.Fatalf("EncryptedSize(%d): %v", size, err)
		}
		if got != want {
			t.Fatalf("EncryptedSize(%d) = %d, want %d", size, got, want)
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

func fmtSscan(raw string, out *int64) (int, error) {
	var value int64
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0, errors.New("not a number")
		}
		value = value*10 + int64(r-'0')
	}
	*out = value
	return 1, nil
}

func TestDecodesPythonNames(t *testing.T) {
	cipher := testCipher(t)
	for _, row := range loadFixtures(t).Names {
		physical, record, err := cipher.StorageName(row.Plain)
		if err != nil {
			t.Fatalf("StorageName(%q): %v", row.Plain, err)
		}
		if physical != row.Physical {
			t.Fatalf("StorageName(%q) = %s, want %s", row.Plain, physical, row.Physical)
		}
		if row.Record == nil {
			if record != nil {
				t.Fatalf("StorageName(%q) returned an unexpected record", row.Plain)
			}
			got, err := cipher.DecodeName(row.Physical)
			if err != nil || got != row.Plain {
				t.Fatalf("DecodeName(%s) = %q, %v", row.Physical, got, err)
			}
			if strings.ToUpper(row.Physical) == row.Physical {
				continue
			}
			upper := strings.ToUpper(row.Physical[:len(cryptfmt.Prefix)]) + strings.ToUpper(row.Physical[len(cryptfmt.Prefix):])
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

func TestReadsPythonCiphertext(t *testing.T) {
	cipher := testCipher(t)
	for _, row := range loadFixtures(t).Files {
		blob, err := base64.StdEncoding.DecodeString(row.Cipher)
		if err != nil {
			t.Fatalf("fixture ciphertext: %v", err)
		}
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

// TestWriteGoFixtures writes the Go-produced fixtures that the Python peer
// checker reads. Run with W4_WRITE_GO_FIXTURES=1 to refresh them.
func TestWriteGoFixtures(t *testing.T) {
	if os.Getenv("W4_WRITE_GO_FIXTURES") != "1" {
		t.Skip("set W4_WRITE_GO_FIXTURES=1 to refresh the go peer fixtures")
	}
	cipher := testCipher(t)
	set := loadFixtures(t)
	out := map[string]any{"passphrase": set.Passphrase}
	names := []map[string]any{}
	for _, name := range []string{"go-short.txt", strings.Repeat("q", 139), strings.Repeat("r", 200), "go-文件-名字.txt"} {
		physical, record, err := cipher.StorageName(name)
		if err != nil {
			t.Fatalf("storage name %q: %v", name, err)
		}
		row := map[string]any{"plain": name, "physical": physical}
		if record != nil {
			row["record"] = base64.StdEncoding.EncodeToString(record)
		}
		names = append(names, row)
	}
	out["names"] = names
	files := []map[string]any{}
	for _, size := range []int64{0, 1, 65536, 65537, 131073} {
		data := payload(size, uint32(size)+7)
		var blob bytes.Buffer
		if err := cryptfmt.EncryptStream(context.Background(), cipher, &blob, bytes.NewReader(data), &size); err != nil {
			t.Fatalf("encrypt %d: %v", size, err)
		}
		sum := sha256.Sum256(data)
		files = append(files, map[string]any{
			"size":      size,
			"plain_sha": hex.EncodeToString(sum[:]),
			"cipher_b64": base64.StdEncoding.EncodeToString(blob.Bytes()),
		})
	}
	out["files"] = files
	raw, err := json.MarshalIndent(out, "", " ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	target := filepath.Join("..", "..", "testdata", "cryptfmt", "go-v1.json")
	if err := os.WriteFile(target, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", target, err)
	}
}
