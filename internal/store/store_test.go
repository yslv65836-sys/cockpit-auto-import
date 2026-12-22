package store

import (
	"testing"

	"cockpit-auto-import/internal/crypto"
)

func TestParseAccountLines(t *testing.T) {
	raw := `
# comment line
a@example.com---pass1---JBSWY3DPEHPK3PXP
b@example.com----pass2----SECRET2
c@example.com|pass3
d@example.com--pass4--SECRET4
a@example.com---pass1new---NEWSECRET
invalid_line_no_at---pass
`
	list := ParseAccountLines(raw)
	if len(list) != 4 {
		t.Fatalf("expected 4 accounts, got %d", len(list))
	}
	if list[3].Email != "d@example.com" || list[3].Password != "pass4" || list[3].TOTPSecret != "SECRET4" {
		t.Fatalf("unexpected double-dash account: %+v", list[3])
	}
	if list[0].Email != "a@example.com" || list[0].Password != "pass1new" || list[0].TOTPSecret != "NEWSECRET" {
		t.Fatalf("unexpected deduped first account: %+v", list[0])
	}
	if list[1].TOTPSecret != "SECRET2" {
		t.Fatalf("unexpected second account: %+v", list[1])
	}
	if list[2].TOTPSecret != "" {
		t.Fatalf("expected empty totp for third account: %+v", list[2])
	}
}

func TestDPAPIRoundTrip(t *testing.T) {
	orig := []byte("secret-payload-123")
	enc, err := crypto.Protect(orig)
	if err != nil {
		t.Fatalf("Protect failed: %v", err)
	}
	dec, err := crypto.Unprotect(enc)
	if err != nil {
		t.Fatalf("Unprotect failed: %v", err)
	}
	if string(dec) != string(orig) {
		t.Fatalf("round-trip mismatch: got %q", string(dec))
	}
}
