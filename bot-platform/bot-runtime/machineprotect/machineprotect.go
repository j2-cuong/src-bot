// Package machineprotect protects local secrets with an operating-system
// facility bound to the machine running the program.
package machineprotect

import "errors"

// ErrUnsupported is returned on operating systems without a machine-bound
// implementation.
var ErrUnsupported = errors.New("machine-bound secret protection is unsupported on this platform")
