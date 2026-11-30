package engines

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"time"
)

// Fernet parameters from service/storage/mountConfig.py. A saved crypt
// passphrase must stay readable by the frozen Python build and vice versa, so
// the wire format (version byte, big-endian timestamp, AES-128-CBC with PKCS7
// padding, HMAC-SHA256 over everything before the tag) is reproduced exactly.
const (
	sealPrefix  = "fernet:v1:"
	sealVersion = 0x80
	// sealHeader is version byte + 8-byte timestamp + 16-byte IV.
	sealHeader = 1 + 8 + aes.BlockSize
)

// sealer seals a mount passphrase under a key derived from the app secret.
type sealer struct{ key []byte }

func newSealer(secret string) *sealer {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("TaoSync/mount-encryption-key/v1"))
	return &sealer{key: mac.Sum(nil)}
}

// seal returns the stored form: the prefix followed by a Fernet token.
func (s *sealer) seal(plaintext string) (string, error) {
	block, err := aes.NewCipher(s.key[16:])
	if err != nil {
		return "", err
	}
	padding := aes.BlockSize - len(plaintext)%aes.BlockSize
	padded := make([]byte, 0, len(plaintext)+padding)
	padded = append(padded, plaintext...)
	for index := 0; index < padding; index++ {
		padded = append(padded, byte(padding))
	}
	ciphertext := make([]byte, len(padded))
	iv := make([]byte, aes.BlockSize)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, padded)

	token := make([]byte, 0, sealHeader+len(ciphertext)+sha256.Size)
	token = append(token, sealVersion)
	stamp := make([]byte, 8)
	binary.BigEndian.PutUint64(stamp, uint64(time.Now().Unix()))
	token = append(token, stamp...)
	token = append(token, iv...)
	token = append(token, ciphertext...)
	token = append(token, hmacTag(s.key[:16], token)...)
	return sealPrefix + base64.RawURLEncoding.EncodeToString(token), nil
}

// open reverses seal, refusing anything it cannot authenticate.
func (s *sealer) open(value any) (string, error) {
	sealed, ok := value.(string)
	if !ok || !strings.HasPrefix(sealed, sealPrefix) {
		return "", errUnopenable
	}
	token, err := base64.RawURLEncoding.DecodeString(sealed[len(sealPrefix):])
	if err != nil || len(token) < sealHeader+sha256.Size+aes.BlockSize {
		return "", errUnopenable
	}
	split := len(token) - sha256.Size
	if subtle.ConstantTimeCompare(token[split:], hmacTag(s.key[:16], token[:split])) != 1 {
		return "", errUnopenable
	}
	iv := token[9:sealHeader]
	body := token[sealHeader:split]
	if len(body)%aes.BlockSize != 0 {
		return "", errUnopenable
	}
	block, err := aes.NewCipher(s.key[16:])
	if err != nil {
		return "", err
	}
	plain := make([]byte, len(body))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, body)
	padding := int(plain[len(plain)-1])
	if padding == 0 || padding > aes.BlockSize || padding > len(plain) {
		return "", errUnopenable
	}
	for _, value := range plain[len(plain)-padding:] {
		if int(value) != padding {
			return "", errUnopenable
		}
	}
	return string(plain[:len(plain)-padding]), nil
}

// errUnopenable is mountConfig's "cannot open the saved mount encryption key".
var errUnopenable = errors.New("cannot open the saved mount encryption key")

func hmacTag(key, message []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(message)
	return mac.Sum(nil)
}
