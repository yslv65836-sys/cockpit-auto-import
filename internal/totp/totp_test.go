package totp

import (
	"context"
	"testing"
)

func TestGenerateAndCleanSecret(t *testing.T) {
	if got := CleanSecret(" jbsw-y3dp ehpk 3pxp== "); got != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("unexpected cleaned secret: %q", got)
	}
	code, rem, err := Generate(context.Background(), "JBSWY3DPEHPK3PXP", 0)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	if len(code) != 6 {
		t.Fatalf("expected 6-digit code, got %q", code)
	}
	if rem < 1 || rem > 30 {
		t.Fatalf("unexpected remaining seconds: %d", rem)
	}
}
