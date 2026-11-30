package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fixtureCookies is testdata/cookies.json, produced by the frozen Tornado
// implementation (testdata/gen_cookie.py).
type fixtureCookies struct {
	Secret      string `json:"secret"`
	StaticSecret string `json:"staticSecret"`
	Timestamp   int64  `json:"timestamp"`
	Cookies     map[string]struct {
		Name    string         `json:"name"`
		Value   string         `json:"value"`
		Payload map[string]any `json:"payload"`
	} `json:"cookies"`
	WrongSecretCookie string `json:"wrongSecretCookie"`
}

func loadFixture(t *testing.T) fixtureCookies {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "cookies.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (run testdata/gen_cookie.py)", path, err)
	}
	var fixtures fixtureCookies
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return fixtures
}

func fixtureTime(t *testing.T, fixtures fixtureCookies) time.Time {
	t.Helper()
	return time.Unix(fixtures.Timestamp, 0)
}

// TestVerifyFrozenCookie proves a cookie signed by the frozen Python version is
// accepted by the Go implementation, for both cookie names.
func TestVerifyFrozenCookie(t *testing.T) {
	fixtures := loadFixture(t)
	if len(fixtures.Cookies) != 2 {
		t.Fatalf("expected 2 fixtures, got %d", len(fixtures.Cookies))
	}
	for kind, cookie := range fixtures.Cookies {
		raw, err := VerifyCookie(fixtures.Secret, cookie.Name, cookie.Value, 3650, fixtureTime(t, fixtures))
		if err != nil {
			t.Fatalf("%s: frozen cookie rejected: %v", kind, err)
		}
		session, err := UnmarshalSession(raw)
		if err != nil {
			t.Fatalf("%s: payload unreadable: %v", kind, err)
		}
		if int64(session.ID) != int64(cookie.Payload["id"].(float64)) ||
			session.UserName != cookie.Payload["userName"] || session.SV != cookie.Payload["sv"] {
			t.Fatalf("%s: payload = %+v, want %+v", kind, session, cookie.Payload)
		}
	}
}

// TestFrozenCookieRejectsWrongSecretAndName covers the negative cases.
func TestFrozenCookieRejectsWrongSecretAndName(t *testing.T) {
	fixtures := loadFixture(t)
	httpCookie := fixtures.Cookies["http"]
	if _, err := VerifyCookie("another-secret", httpCookie.Name, httpCookie.Value, 3650, fixtureTime(t, fixtures)); err == nil {
		t.Fatal("cookie verified with the wrong secret")
	}
	if _, err := VerifyCookie(fixtures.Secret, CookieHTTPS, httpCookie.Value, 3650, fixtureTime(t, fixtures)); err == nil {
		t.Fatal("cookie verified under the wrong name")
	}
	if _, err := VerifyCookie(fixtures.Secret, httpCookie.Name, fixtures.WrongSecretCookie, 3650, fixtureTime(t, fixtures)); err == nil {
		t.Fatal("foreign cookie verified")
	}
	tampered := httpCookie.Value[:len(httpCookie.Value)-1] + "0"
	if _, err := VerifyCookie(fixtures.Secret, httpCookie.Name, tampered, 3650, fixtureTime(t, fixtures)); err == nil {
		t.Fatal("tampered signature verified")
	}
}

// TestFrozenCookieExpires proves the max_age_days check uses the same window as
// BaseHandler._get_signed_cookie().
func TestFrozenCookieExpires(t *testing.T) {
	fixtures := loadFixture(t)
	cookie := fixtures.Cookies["http"]
	issued := fixtureTime(t, fixtures)
	if _, err := VerifyCookie(fixtures.Secret, cookie.Name, cookie.Value, 2, issued.Add(3*24*time.Hour)); err == nil {
		t.Fatal("expired cookie accepted")
	}
	if _, err := VerifyCookie(fixtures.Secret, cookie.Name, cookie.Value, 2, issued.Add(36*time.Hour)); err != nil {
		t.Fatalf("cookie inside the window rejected: %v", err)
	}
}

// TestWriteGoCookies emits values the frozen implementation must accept; the
// companion script testdata/gen_cookie.py decodes them.
func TestWriteGoCookies(t *testing.T) {
	fixtures := loadFixture(t)
	issued := fixtureTime(t, fixtures)
	produced := map[string]any{}
	for kind, cookie := range fixtures.Cookies {
		payload, err := json.Marshal(SessionUser{
			ID:       int64(cookie.Payload["id"].(float64)),
			UserName: cookie.Payload["userName"].(string),
			SV:       cookie.Payload["sv"].(string),
		})
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		produced[kind] = SignCookie(fixtures.Secret, cookie.Name, payload, issued)
	}
	path := filepath.Join("..", "..", "testdata", "cookies-go.json")
	data, err := json.MarshalIndent(produced, "", "  ")
	if err != nil {
		t.Fatalf("marshal cookies: %v", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestRoundTrip proves Go-signed values verify with Go.
func TestRoundTrip(t *testing.T) {
	now := time.Unix(1700000000, 0)
	payload := []byte(`{"id":1,"userName":"admin","sv":"abc"}`)
	value := SignCookie("secret", CookieHTTP, payload, now)
	raw, err := VerifyCookie("secret", CookieHTTP, value, 2, now)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if string(raw) != string(payload) {
		t.Fatalf("payload = %s, want %s", raw, payload)
	}
}

// TestSignFormat pins the exact Tornado v2 wire format.
func TestSignFormat(t *testing.T) {
	value := SignCookie("static-secret", CookieHTTP, []byte("payload"), time.Unix(1700000000, 0))
	// Tornado's create_signed_value returns the signed prefix (with its trailing pipe)
	// followed by a 64-character hex signature.
	const want = "2|1:0|10:1700000000|8:tao_sync|12:cGF5bG9hZA==|"
	if len(value) <= len(want) || value[:len(want)] != want {
		t.Fatalf("value = %q, want prefix %q", value, want)
	}
	signature := value[len(want):]
	if len(signature) != 64 {
		t.Fatalf("signature length = %d, want 64", len(signature))
	}
}
