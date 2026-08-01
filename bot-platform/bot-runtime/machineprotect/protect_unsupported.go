//go:build !windows

package machineprotect

// Protect is unavailable outside Windows.
func Protect(_, _ []byte) ([]byte, error) {
	return nil, ErrUnsupported
}

// Unprotect is unavailable outside Windows.
func Unprotect(_, _ []byte) ([]byte, error) {
	return nil, ErrUnsupported
}
