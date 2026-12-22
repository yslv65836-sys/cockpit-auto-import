//go:build !windows

package crypto

// Protect returns data unchanged on non-Windows platforms.
func Protect(plain []byte) ([]byte, error) {
	out := make([]byte, len(plain))
	copy(out, plain)
	return out, nil
}

// Unprotect returns data unchanged on non-Windows platforms.
func Unprotect(cipher []byte) ([]byte, error) {
	out := make([]byte, len(cipher))
	copy(out, cipher)
	return out, nil
}
