//go:build !release

package accountvault

// Diagnostic builds keep the compressed catalog portable without applying a
// per-build encryption key. Release builds use the authenticated protector.
type embeddedProtector struct{}

func newEmbeddedProtector() (*embeddedProtector, error) {
	return &embeddedProtector{}, nil
}

func (*embeddedProtector) Protect(plaintext, _ []byte) ([]byte, error) {
	return append([]byte(nil), plaintext...), nil
}

func (*embeddedProtector) Unprotect(blob, _ []byte) ([]byte, error) {
	return append([]byte(nil), blob...), nil
}

func (*embeddedProtector) Clear() {}
