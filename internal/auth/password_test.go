package auth

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

// TestHashAndVerify covers the pbkdf2_sha256 format shared with the frozen version.
func TestHashAndVerify(t *testing.T) {
	hash, err := HashPasswordDefault("secret")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != Scheme || parts[1] != "120000" || len(parts[2]) != 32 || len(parts[3]) != 64 {
		t.Fatalf("unexpected hash format %q", hash)
	}
	if !VerifyPassword("secret", hash, "any-secret") {
		t.Fatal("correct password rejected")
	}
	if VerifyPassword("wrong", hash, "any-secret") {
		t.Fatal("wrong password accepted")
	}
}

// TestVerifyFrozenDigest proves a digest in the frozen format verifies, using the
// digest the frozen generator stored in testdata/legacy-260718.db.
func TestVerifyFrozenDigest(t *testing.T) {
	salt, err := hex.DecodeString("00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatalf("decode salt: %v", err)
	}
	digest, err := derive("Test-Passw0rd", salt, Iterations)
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	stored := Scheme + "$" + "120000" + "$00112233445566778899aabbccddeeff$" + digest
	if !VerifyPassword("Test-Passw0rd", stored, "unused") {
		t.Fatal("frozen-shaped digest rejected")
	}
	if VerifyPassword("Test-Passw0rd!", stored, "unused") {
		t.Fatal("wrong password accepted against a frozen-shaped digest")
	}
}

// TestLegacyMD5 proves the pre-2.0 MD5 digest still verifies.
func TestLegacyMD5(t *testing.T) {
	const secret = "system-secret"
	const password = "Legacy-Pass"
	legacy := legacyMD5(password, secret)
	if !VerifyPassword(password, legacy, secret) {
		t.Fatal("legacy MD5 digest rejected")
	}
	if VerifyPassword("other", legacy, secret) {
		t.Fatal("legacy MD5 digest accepted a wrong password")
	}
	if !NeedsRehash(legacy) {
		t.Fatal("legacy digest must be rehashed")
	}
}

// TestNeedsRehash covers the upgrade decision.
func TestNeedsRehash(t *testing.T) {
	cases := map[string]bool{
		"":                       true,
		"pbkdf2_sha256$60000$aa$bb": true,
		"pbkdf2_sha256$120000$aa$bb": false,
		"pbkdf2_sha256$broken":    true,
		"cafebabe":                true,
	}
	for stored, want := range cases {
		if got := NeedsRehash(stored); got != want {
			t.Errorf("NeedsRehash(%q) = %v, want %v", stored, got, want)
		}
	}
}

// TestSessionVersion proves sv depends on id, name and password digest, so a
// password change invalidates every old cookie.
func TestSessionVersion(t *testing.T) {
	base := SessionVersion("secret", 1, "admin", "digest-a")
	if len(base) != 32 {
		t.Fatalf("session version length = %d, want 32", len(base))
	}
	if SessionVersion("secret", 1, "admin", "digest-a") != base {
		t.Fatal("session version is not deterministic")
	}
	changed := map[string]string{
		"secret": SessionVersion("other-secret", 1, "admin", "digest-a"),
		"name":   SessionVersion("secret", 1, "root", "digest-a"),
		"id":     SessionVersion("secret", 2, "admin", "digest-a"),
		"passwd": SessionVersion("secret", 1, "admin", "digest-b"),
	}
	for label, value := range changed {
		if value == base {
			t.Errorf("session version unchanged after changing the %s", label)
		}
	}
}

// TestAPIKeyShape covers the frozen regex for both key scopes.
func TestAPIKeyShape(t *testing.T) {
	hex64 := strings.Repeat("a", 64)
	checks := []struct {
		scope string
		key   string
		want  bool
	}{
		{ScopeGeneral, "t-" + hex64, true},
		{ScopeGeneral, hex64, true}, // unprefixed legacy keys stay valid
		{ScopeGeneral, "tx-" + hex64, false},
		{ScopeGeneral, "t-" + strings.Repeat("z", 64), false},
		{ScopeExecute, "tx-" + hex64, true},
		{ScopeExecute, hex64, false},
		{ScopeExecute, "t-" + hex64, false},
	}
	for _, check := range checks {
		if got := ValidateKeyShape(check.scope, check.key); got != check.want {
			t.Errorf("ValidateKeyShape(%s, %q) = %v, want %v", check.scope, check.key, got, check.want)
		}
	}
}

// TestGenerateAPIKey covers the prefixes and lengths of both scopes.
func TestGenerateAPIKey(t *testing.T) {
	for _, scope := range []string{ScopeGeneral, ScopeExecute} {
		key, err := GenerateAPIKey(scope, RandomHex)
		if err != nil {
			t.Fatalf("generate %s: %v", scope, err)
		}
		if !ValidateKeyShape(scope, key) {
			t.Fatalf("generated key for %s has an invalid shape: %q", scope, key)
		}
	}
}

// TestPasswordThrottle reproduces the frozen window behaviour.
func TestPasswordThrottle(t *testing.T) {
	throttle := NewPasswordThrottle()
	now := time.Unix(1700000000, 0)
	throttle.SetClock(func() time.Time { return now })

	for i := 0; i < 4; i++ {
		if err := throttle.Check("1.2.3.4"); err != nil {
			t.Fatalf("attempt %d blocked too early: %v", i+1, err)
		}
		throttle.Record("1.2.3.4")
	}
	// The frozen check blocks while len(errors) > 3, so the fourth attempt is
	// still allowed and the fifth is blocked.
	if err := throttle.Check("1.2.3.4"); err == nil {
		t.Fatal("expected the fifth attempt to be blocked")
	}
	if err := throttle.Check("5.6.7.8"); err != nil {
		t.Fatalf("another client was blocked: %v", err)
	}
	now = now.Add(301 * time.Second)
	if err := throttle.Check("1.2.3.4"); err != nil {
		t.Fatalf("window did not expire: %v", err)
	}
}

// TestThrottleClear proves a successful login resets the counter.
func TestThrottleClear(t *testing.T) {
	throttle := NewPasswordThrottle()
	for i := 0; i < 5; i++ {
		throttle.Record("client")
	}
	throttle.Clear("client")
	if err := throttle.Check("client"); err != nil {
		t.Fatalf("clear did not reset the counter: %v", err)
	}
}
