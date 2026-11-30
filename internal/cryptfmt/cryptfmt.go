// Package cryptfmt is the Go peer of the frozen TaoSync backup codec v1.
//
// It is a byte-compatible port of the frozen Python module
// service/storage/backupCipher.py (commit 4c5c658). Names use AES-SIV and files
// use AES-GCM records, so a backup written by either implementation can be read
// by the other. Every size below is in bytes.
//
// File layout: magic/version | 32-byte random salt | AES-GCM records, where all
// but the final record carry 64 KiB of plaintext and the final record carries
// 1..64 KiB (0 only for an empty file). The header is associated data. A
// per-file HKDF key and a 96-bit big-endian nonce (2*record index + final flag)
// bind each record to its file, position and finality; there are no
// unauthenticated length fields.
//
// Names: up to 139 UTF-8 bytes use "tsb-1-" plus unpadded base32 of the AES-SIV
// ciphertext. Longer names use "tsb-2-" plus the SHA-256 of a domain-separated
// AES-SIV record stored beside them as "tsb-n-" plus the same digest. Equal
// names under one passphrase are linkable and names are never Unicode
// normalized.
package cryptfmt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/scrypt"
)

// Reserved backup name prefixes and wire constants.
const (
	Prefix       = "tsb-1-"
	LongPrefix   = "tsb-2-"
	RecordPrefix = "tsb-n-"

	Magic      = "TSBK\x01"
	SaltSize   = 32
	TagSize    = 16
	ChunkSize  = 64 * 1024
	RecordSize = ChunkSize + TagSize
	HeaderSize = len(Magic) + SaltSize
	MaxRecords = uint64(1) << 32

	// OwnershipPrefixSize is the leading ciphertext needed to prove ownership.
	OwnershipPrefixSize = HeaderSize + RecordSize + 1
	// MaxNameRecord bounds one stored long-name record.
	MaxNameRecord = 4096 + TagSize
	// MaxEncodedName is the filesystem component limit for encrypted names.
	MaxEncodedName = 255
	// ShortNameLimit is the longest cleartext component encoded inline.
	ShortNameLimit = 139

	nameAAD   = "TaoSync backup name v1"
	longAAD   = "TaoSync long backup name v2"
	kdfSalt   = "TaoSync backup passphrase v1"
	fileInfo  = "TaoSync backup file v1"
	base32Pad = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
)

// ErrInvalidTag reports a failed AES-SIV authentication.
var ErrInvalidTag = errors.New("invalid tag")

// ErrForeignBackupName: the physical component is outside the reserved "tsb-" namespace.
var ErrForeignBackupName = errors.New("not a backup name")

// ErrInvalidBackupName: a reserved name is malformed, unsupported or unauthenticated.
var ErrInvalidBackupName = errors.New("invalid backup name")

// ErrInvalidBackupData: the encrypted stream is malformed, incomplete or unauthenticated.
var ErrInvalidBackupData = errors.New("invalid backup data")

// NamespaceError carries a stable message key for the viewer, matching the
// frozen BackupNamespaceError keys.
type NamespaceError struct{ Key string }

func (e *NamespaceError) Error() string { return e.Key }

// Namespace message keys.
const (
	KeyNameTooLong        = "crypt_name_too_long"
	KeyNameRecordInvalid  = "crypt_name_record_invalid"
	KeyNameConflict       = "crypt_name_conflict"
	KeyPathBusy           = "crypt_path_busy"
)

var base32Codec = base32.NewEncoding(base32Pad).WithPadding(base32.NoPadding)

// Cipher holds the keys derived from one backup passphrase. Streams do not own
// their I/O.
type Cipher struct {
	names *SIV
	files []byte
}

// New derives the reusable keys for one passphrase (scrypt N=2^17 r=8 p=1).
//
// The fixed v1 domain salt keeps names portable without a vault header; the KDF
// output is split into independent name (AES-SIV) and file root keys.
func New(passphrase string) (*Cipher, error) {
	return NewFromPassphrase([]byte(passphrase))
}

// NewFromPassphrase is New for a byte passphrase.
func NewFromPassphrase(passphrase []byte) (*Cipher, error) {
	if len(passphrase) == 0 {
		return nil, errors.New("a non-empty passphrase is required")
	}
	keys, err := scrypt.Key(passphrase, []byte(kdfSalt), 1<<17, 8, 1, 96)
	if err != nil {
		return nil, err
	}
	return NewFromKeys(keys[:64], keys[64:])
}

// NewFromKeys builds a Cipher from already derived keys (64-byte SIV key and
// 32-byte file root key). Tests and callers that cache a KDF result use it.
func NewFromKeys(nameKey, fileKey []byte) (*Cipher, error) {
	names, err := NewSIV(nameKey)
	if err != nil {
		return nil, err
	}
	if len(fileKey) != 32 {
		return nil, errors.New("file key must be 32 bytes")
	}
	return &Cipher{names: names, files: append([]byte(nil), fileKey...)}, nil
}

// FileRootKey returns the 32-byte file root key (used by DecryptWriter).
func (c *Cipher) FileRootKey() []byte { return append([]byte(nil), c.files...) }

// EncryptedSize is the exact wire length for n plaintext bytes.
func EncryptedSize(n int64) (int64, error) {
	if n < 0 || uint64(n) > MaxRecords*ChunkSize {
		return 0, errors.New("plaintext size outside v1 limits")
	}
	records := (n + ChunkSize - 1) / ChunkSize
	if records < 1 {
		records = 1
	}
	return int64(HeaderSize) + n + records*TagSize, nil
}

// DecryptedSize infers (but does not authenticate) the plaintext length and
// rejects impossible sizes.
func DecryptedSize(n int64) (int64, error) {
	body := n - int64(HeaderSize)
	if body == TagSize {
		return 0, nil
	}
	full := body / RecordSize
	tail := body % RecordSize
	if body < TagSize || (tail > 0 && tail <= TagSize) || uint64(full+boolToInt(tail > 0)) > MaxRecords {
		return 0, fmt.Errorf("%w: invalid ciphertext size", ErrInvalidBackupData)
	}
	if tail < TagSize {
		tail = TagSize
	}
	return full*ChunkSize + (tail - TagSize), nil
}

func boolToInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

// IsReservedBackupName reports whether a physical component is in the reserved
// "tsb-" namespace.
func IsReservedBackupName(name string) bool {
	return len(name) >= 4 && strings.EqualFold(name[:4], "tsb-")
}

// LogicalName validates one cleartext component (file and directory names share
// one namespace).
func LogicalName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return fmt.Errorf("%w: invalid logical name component", ErrInvalidBackupName)
	}
	if !utf8.ValidString(name) {
		return fmt.Errorf("%w: invalid logical name component", ErrInvalidBackupName)
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 32 {
			return fmt.Errorf("%w: invalid logical name component", ErrInvalidBackupName)
		}
	}
	return nil
}

// EncodeName encodes one component into its inline "tsb-1-" spelling.
func (c *Cipher) EncodeName(name string) (string, error) {
	if err := LogicalName(name); err != nil {
		return "", err
	}
	raw := []byte(name)
	if len(Prefix)+((len(raw)+TagSize)*8+4)/5 > MaxEncodedName {
		return "", fmt.Errorf("%w: encoded component exceeds 255 bytes", ErrInvalidBackupName)
	}
	sealed, err := c.names.Seal(raw, []byte(nameAAD))
	if err != nil {
		return "", err
	}
	return Prefix + encodeBase32(sealed), nil
}

// StorageName returns the physical component for a logical name plus, for long
// names, the record that must be stored beside it.
func (c *Cipher) StorageName(name string) (string, []byte, error) {
	if err := LogicalName(name); err != nil {
		return "", nil, err
	}
	raw := []byte(name)
	if len(raw) <= ShortNameLimit {
		encoded, err := c.EncodeName(name)
		return encoded, nil, err
	}
	if len(raw)+TagSize > MaxNameRecord {
		return "", nil, &NamespaceError{Key: KeyNameTooLong}
	}
	record, err := c.names.Seal(raw, []byte(longAAD))
	if err != nil {
		return "", nil, err
	}
	return LongPrefix + recordDigest(record), record, nil
}

// DecodeRecord authenticates a stored long-name record for physical.
func (c *Cipher) DecodeRecord(physical string, record []byte) (string, error) {
	if len(record) <= ShortNameLimit+TagSize || len(record) > MaxNameRecord ||
		!strings.EqualFold(physical, LongPrefix+recordDigest(record)) {
		return "", &NamespaceError{Key: KeyNameRecordInvalid}
	}
	raw, err := c.names.Open(record, []byte(longAAD))
	if err != nil {
		return "", &NamespaceError{Key: KeyNameRecordInvalid}
	}
	name := string(raw)
	if !utf8.ValidString(name) {
		return "", &NamespaceError{Key: KeyNameRecordInvalid}
	}
	if err := LogicalName(name); err != nil {
		return "", &NamespaceError{Key: KeyNameRecordInvalid}
	}
	return name, nil
}

// DecodeName decodes an inline "tsb-1-" component. ASCII case variations are
// accepted; a foreign name is never returned as cleartext.
func (c *Cipher) DecodeName(physical string) (string, error) {
	if !IsReservedBackupName(physical) {
		return "", ErrForeignBackupName
	}
	if len(physical) > MaxEncodedName || !isASCII(physical) || !strings.HasPrefix(strings.ToLower(physical), Prefix) {
		return "", fmt.Errorf("%w: invalid or unsupported backup name", ErrInvalidBackupName)
	}
	token := strings.ToLower(physical[len(Prefix):])
	raw, err := base32Codec.DecodeString(strings.ToUpper(token))
	if err != nil || len(raw) <= TagSize || encodeBase32(raw) != token {
		return "", fmt.Errorf("%w: noncanonical backup name", ErrInvalidBackupName)
	}
	plain, err := c.names.Open(raw, []byte(nameAAD))
	if err != nil {
		return "", fmt.Errorf("%w: invalid or unauthenticated backup name", ErrInvalidBackupName)
	}
	name := string(plain)
	if !utf8.ValidString(name) {
		return "", fmt.Errorf("%w: invalid or unauthenticated backup name", ErrInvalidBackupName)
	}
	if err := LogicalName(name); err != nil {
		return "", fmt.Errorf("%w: invalid or unauthenticated backup name", ErrInvalidBackupName)
	}
	return name, nil
}

// AuthenticatePrefix verifies one GCM record before replacing or deleting an
// existing file.
func (c *Cipher) AuthenticatePrefix(data []byte) error {
	if len(data) < HeaderSize || !strings.HasPrefix(string(data[:HeaderSize]), Magic) {
		return &NamespaceError{Key: KeyNameConflict}
	}
	header := data[:HeaderSize]
	final := len(data) < OwnershipPrefixSize
	var block []byte
	if final {
		block = data[HeaderSize:]
	} else {
		block = data[HeaderSize : len(data)-1]
	}
	aead, err := c.fileCipher(header)
	if err != nil {
		return &NamespaceError{Key: KeyNameConflict}
	}
	if _, err := aead.Open(nil, nonce(0, final), block, header); err != nil {
		return &NamespaceError{Key: KeyNameConflict}
	}
	return nil
}

func (c *Cipher) fileCipher(header []byte) (cipher.AEAD, error) {
	key, err := c.fileKey(header)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// fileKey derives the per-file GCM key from the header salt.
func (c *Cipher) fileKey(header []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, c.files, header[len(Magic):], fileInfo, 32)
}

func nonce(number uint64, final bool) []byte {
	out := make([]byte, 12)
	value := 2 * number
	if final {
		value++
	}
	binary.BigEndian.PutUint64(out[4:], value)
	return out
}

func recordDigest(record []byte) string {
	sum := sha256.Sum256(record)
	return hex.EncodeToString(sum[:])
}

func encodeBase32(data []byte) string {
	return strings.ToLower(base32Codec.EncodeToString(data))
}

func isASCII(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] >= 0x80 {
			return false
		}
	}
	return true
}

func randomBytes(n int) ([]byte, error) {
	out := make([]byte, n)
	if _, err := rand.Read(out); err != nil {
		return nil, err
	}
	return out, nil
}
