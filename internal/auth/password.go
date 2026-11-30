// Package auth reproduces TaoSync's credential material: the PBKDF2 password
// hash, the legacy MD5 fallback, the per-user session version and the Tornado
// signed cookie.
package auth

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"strconv"
	"strings"
)

const (
	// Scheme is commonUtils.PASSWD_SCHEME.
	Scheme = "pbkdf2_sha256"
	// Iterations is commonUtils.PASSWD_ITERATIONS.
	Iterations = 120000
	saltBytes  = 16
)

// HashPassword produces "pbkdf2_sha256$iterations$salt$digest" with a random
// 16-byte salt, matching commonUtils.hashPasswd.
func HashPassword(password string, randHex func(int) (string, error)) (string, error) {
	salt, err := randHex(saltBytes)
	if err != nil {
		return "", err
	}
	saltBytes, err := hex.DecodeString(salt)
	if err != nil {
		return "", err
	}
	digest, err := derive(password, saltBytes, Iterations)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s$%d$%s$%s", Scheme, Iterations, salt, digest), nil
}

func derive(password string, salt []byte, iterations int) (string, error) {
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(key), nil
}

// VerifyPassword checks a stored hash, accepting the legacy MD5 digest that
// commonUtils.verifyPasswd still honours.
func VerifyPassword(password, stored, secret string) bool {
	if stored == "" || password == "" && stored == "" {
		return false
	}
	if strings.HasPrefix(stored, Scheme+"$") {
		parts := strings.SplitN(stored, "$", 4)
		if len(parts) != 4 {
			return false
		}
		iterations, err := strconv.Atoi(parts[1])
		if err != nil {
			return false
		}
		salt, err := hex.DecodeString(parts[2])
		if err != nil {
			return false
		}
		actual, err := derive(password, salt, iterations)
		if err != nil {
			return false
		}
		return hmac.Equal([]byte(actual), []byte(parts[3]))
	}
	return hmac.Equal([]byte(legacyMD5(password, secret)), []byte(stored))
}

// NeedsRehash reports whether a stored digest should be upgraded to the current
// scheme/iteration count (commonUtils.passwdNeedsRehash).
func NeedsRehash(stored string) bool {
	if !strings.HasPrefix(stored, Scheme+"$") {
		return true
	}
	parts := strings.SplitN(stored, "$", 4)
	if len(parts) < 2 {
		return true
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil {
		return true
	}
	return iterations < Iterations
}

func legacyMD5(password, secret string) string {
	sum := md5.Sum([]byte(password + secret))
	return hex.EncodeToString(sum[:])
}

// SessionVersion derives the value stored in the session cookie in place of the
// password digest (commonUtils.sessionVersion). Changing the password changes
// user.passwd and therefore invalidates every existing cookie.
func SessionVersion(secret string, id int64, userName, passwd string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(fmt.Sprintf("%d:%s:%s", id, userName, passwd)))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// HashPasswordDefault uses crypto/rand for the salt.
func HashPasswordDefault(password string) (string, error) {
	return HashPassword(password, RandomHex)
}

// RandomHex returns n random bytes as lower-case hex.
func RandomHex(n int) (string, error) { return randomHex(n) }

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := cryptoRandRead(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// ErrInvalidDigest is returned by ParseDigest for malformed input.
var ErrInvalidDigest = errors.New("invalid password digest")

var _ hash.Hash = sha256.New()
