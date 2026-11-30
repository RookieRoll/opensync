package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func cryptoRandRead(buf []byte) (int, error) { return rand.Read(buf) }

// Cookie names from controller/baseController.py.
const (
	// CookieHTTP is used for plain HTTP connections.
	CookieHTTP = "tao_sync"
	// CookieHTTPS is used for TLS connections; the __Host- prefix pins it to a
	// host and requires Path=/ and Secure with no Domain attribute.
	CookieHTTPS = "__Host-tao_sync"
)

// SessionUser is the JSON payload of the signed cookie (buildSessionCookie).
type SessionUser struct {
	ID       int64  `json:"id"`
	UserName string `json:"userName"`
	SV       string `json:"sv"`
}

// CookieName picks the cookie for the request protocol, as BaseHandler does.
func CookieName(tls bool) string {
	if tls {
		return CookieHTTPS
	}
	return CookieHTTP
}

// SignCookie produces a Tornado v2 signed value for name, exactly as
// tornado.web.create_signed_value does:
//
//	2|<len>:<key_version>|<len>:<timestamp>|<len>:<name>|<len>:<base64 value>|<hex hmac-sha256>
//
// The frozen version signs with cookie_secret=server['passwdStr'], i.e. the
// content of data/secret.key.
func SignCookie(secret, name string, value []byte, at time.Time) string {
	encoded := base64.StdEncoding.EncodeToString(value)
	timestamp := strconv.FormatInt(at.Unix(), 10)
	// Tornado joins the fields with '|' and appends one final empty field, so the
	// signed prefix ends with a single pipe before the signature.
	toSign := "2|" +
		lengthField("0") +
		lengthField(timestamp) +
		lengthField(name) +
		lengthField(encoded)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(toSign))
	return toSign + hex.EncodeToString(mac.Sum(nil))
}

func lengthField(value string) string {
	return strconv.Itoa(len(value)) + ":" + value + "|"
}

var (
	errBadSignature   = errors.New("bad signature")
	errCookieExpired  = errors.New("cookie expired")
	errMalformedValue = errors.New("malformed signed value field")
	errUnknownVersion = errors.New("unsupported signed value version")
	errKeyVersion     = errors.New("unknown key version")
)

// VerifyCookie decodes and validates a signed cookie value, returning the raw
// payload bytes. maxAgeDays mirrors BaseHandler._get_signed_user_cookie().
func VerifyCookie(secret, name, raw string, maxAgeDays int, now time.Time) ([]byte, error) {
	rest, ok := strings.CutPrefix(raw, "2|")
	if !ok {
		return nil, errUnknownVersion
	}
	keyVersion, rest, err := consumeField(rest)
	if err != nil {
		return nil, err
	}
	if keyVersion != "0" {
		// cookie_secret is a plain string in the frozen version, so only key
		// version 0 can ever be valid.
		return nil, errKeyVersion
	}
	timestamp, rest, err := consumeField(rest)
	if err != nil {
		return nil, err
	}
	nameField, rest, err := consumeField(rest)
	if err != nil {
		return nil, err
	}
	valueField, signature, err := consumeField(rest)
	if err != nil {
		return nil, err
	}
	signed := raw[:len(raw)-len(signature)]
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signed))
	if !hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(signature)) {
		return nil, errBadSignature
	}
	if nameField != name {
		return nil, fmt.Errorf("cookie name mismatch: %s", nameField)
	}
	issued, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("bad timestamp: %w", err)
	}
	if issued < now.Unix()-int64(maxAgeDays)*86400 {
		return nil, errCookieExpired
	}
	return base64.StdEncoding.DecodeString(valueField)
}

func consumeField(s string) (value, rest string, err error) {
	length, remainder, ok := strings.Cut(s, ":")
	if !ok {
		return "", "", errMalformedValue
	}
	n, convErr := strconv.Atoi(length)
	if convErr != nil || n < 0 || n > len(remainder) {
		return "", "", errMalformedValue
	}
	if len(remainder) <= n || remainder[n] != '|' {
		return "", "", errMalformedValue
	}
	return remainder[:n], remainder[n+1:], nil
}

// SetSessionCookie writes the signed session cookie on w.
func SetSessionCookie(w http.ResponseWriter, secret, name string, user SessionUser, expiresDays int, now time.Time) error {
	payload, err := jsonMarshal(user)
	if err != nil {
		return err
	}
	value := SignCookie(secret, name, payload, now)
	cookie := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   name == CookieHTTPS,
	}
	if expiresDays > 0 {
		cookie.MaxAge = expiresDays * 24 * 60 * 60
		cookie.Expires = now.Add(time.Duration(expiresDays) * 24 * time.Hour)
	}
	w.Header().Add("Set-Cookie", cookie.String())
	return nil
}

// ClearSessionCookie expires the cookie (frozen clear_cookie call).
func ClearSessionCookie(w http.ResponseWriter, name string, now time.Time) {
	cookie := &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   name == CookieHTTPS,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	}
	w.Header().Add("Set-Cookie", cookie.String())
}
