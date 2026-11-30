package engines

import (
	"strings"
	"testing"
)

// TestSealerRoundTripsTheFrozenFernetFormat pins the stored spelling a release
// must stay readable across: "fernet:v1:" plus a Fernet token under the app
// secret. Losing this would make every saved crypt mount unopenable.
func TestSealerRoundTripsTheFrozenFernetFormat(t *testing.T) {
	sealer := newSealer("app-secret")
	sealed, err := sealer.seal("correct horse battery staple")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if !strings.HasPrefix(sealed, "fernet:v1:") {
		t.Fatalf("sealed = %q", sealed)
	}
	opened, err := sealer.open(sealed)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if opened != "correct horse battery staple" {
		t.Fatalf("opened = %q", opened)
	}
}

func TestSealerRefusesForeignOrTamperedValues(t *testing.T) {
	sealer := newSealer("app-secret")
	if _, err := sealer.open("plaintext-key"); err == nil {
		t.Fatal("an unsealed value must be refused")
	}
	sealed, err := sealer.seal("value")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	other := newSealer("other-secret")
	if _, err := other.open(sealed); err == nil {
		t.Fatal("a value sealed under another secret must be refused")
	}
	tampered := sealed[:len(sealed)-2] + "AA"
	if _, err := sealer.open(tampered); err == nil {
		t.Fatal("a tampered token must be refused")
	}
}
