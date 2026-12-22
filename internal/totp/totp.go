package totp

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"strings"
	"time"
)

const periodSeconds = 30

// CleanSecret normalizes a Base32 TOTP secret (removes spaces, dashes, and padding).
func CleanSecret(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = strings.NewReplacer(" ", "", "-", "", "\t", "", "\r", "", "\n", "").Replace(s)
	return strings.TrimRight(s, "=")
}

// Generate computes a 6-digit RFC 6238 TOTP code.
// If minRemainingSeconds > 0 and the current window has fewer seconds left,
// it waits for the next 30-second window so the code won't expire mid-submission.
func Generate(ctx context.Context, secret string, minRemainingSeconds int) (string, int, error) {
	cleaned := CleanSecret(secret)
	if cleaned == "" {
		return "", 0, fmt.Errorf("empty TOTP secret")
	}

	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(cleaned)
	if err != nil {
		return "", 0, fmt.Errorf("invalid base32 TOTP secret: %w", err)
	}

	now := time.Now().Unix()
	remaining := periodSeconds - int(now%periodSeconds)
	if minRemainingSeconds > 0 && remaining <= minRemainingSeconds {
		wait := time.Duration(remaining+1) * time.Second
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", 0, ctx.Err()
		case <-timer.C:
		}
		now = time.Now().Unix()
		remaining = periodSeconds - int(now%periodSeconds)
	}

	counter := uint64(now / periodSeconds)
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)

	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	codeInt := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])

	code := fmt.Sprintf("%06d", codeInt%1000000)
	return code, remaining, nil
}
