//go:build windows

package machineprotect

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	cryptprotectUIForbidden  = 0x1
	cryptprotectLocalMachine = 0x4
	protectedFrameVersion    = 1
)

var (
	crypt32DLL             = syscall.NewLazyDLL("crypt32.dll")
	kernel32DLL            = syscall.NewLazyDLL("kernel32.dll")
	cryptProtectDataProc   = crypt32DLL.NewProc("CryptProtectData")
	cryptUnprotectDataProc = crypt32DLL.NewProc("CryptUnprotectData")
	localFreeProc          = kernel32DLL.NewProc("LocalFree")
)

type dataBlob struct {
	size uint32
	data *byte
}

// Protect encrypts plaintext with Windows DPAPI using machine scope. Purpose
// is authenticated optional entropy and must match when calling Unprotect.
func Protect(plaintext, purpose []byte) ([]byte, error) {
	framed := make([]byte, len(plaintext)+1)
	framed[0] = protectedFrameVersion
	copy(framed[1:], plaintext)
	defer clear(framed)

	input, err := newDataBlob(framed)
	if err != nil {
		return nil, err
	}
	entropy, err := newDataBlob(purpose)
	if err != nil {
		return nil, err
	}

	var output dataBlob
	result, _, callErr := cryptProtectDataProc.Call(
		uintptr(unsafe.Pointer(&input)),
		0,
		blobPointer(&entropy, len(purpose)),
		0,
		0,
		cryptprotectUIForbidden|cryptprotectLocalMachine,
		uintptr(unsafe.Pointer(&output)),
	)
	runtime.KeepAlive(framed)
	runtime.KeepAlive(purpose)
	if result == 0 {
		return nil, windowsCallError("CryptProtectData", callErr)
	}
	return copyAndFreeBlob(&output, false), nil
}

// Unprotect decrypts a machine-bound Windows DPAPI blob. Purpose must be the
// same optional entropy supplied to Protect.
func Unprotect(ciphertext, purpose []byte) ([]byte, error) {
	input, err := newDataBlob(ciphertext)
	if err != nil {
		return nil, err
	}
	entropy, err := newDataBlob(purpose)
	if err != nil {
		return nil, err
	}

	var output dataBlob
	result, _, callErr := cryptUnprotectDataProc.Call(
		uintptr(unsafe.Pointer(&input)),
		0,
		blobPointer(&entropy, len(purpose)),
		0,
		0,
		cryptprotectUIForbidden,
		uintptr(unsafe.Pointer(&output)),
	)
	runtime.KeepAlive(ciphertext)
	runtime.KeepAlive(purpose)
	if result == 0 {
		return nil, windowsCallError("CryptUnprotectData", callErr)
	}
	framed := copyAndFreeBlob(&output, true)
	if len(framed) == 0 || framed[0] != protectedFrameVersion {
		clear(framed)
		return nil, errors.New("CryptUnprotectData returned an invalid secret frame")
	}
	plaintext := append([]byte(nil), framed[1:]...)
	clear(framed)
	return plaintext, nil
}

func newDataBlob(data []byte) (dataBlob, error) {
	if uint64(len(data)) > uint64(^uint32(0)) {
		return dataBlob{}, errors.New("secret is too large for Windows DPAPI")
	}
	if len(data) == 0 {
		return dataBlob{}, nil
	}
	return dataBlob{size: uint32(len(data)), data: &data[0]}, nil
}

func blobPointer(blob *dataBlob, length int) uintptr {
	if length == 0 {
		return 0
	}
	return uintptr(unsafe.Pointer(blob))
}

func copyAndFreeBlob(blob *dataBlob, wipe bool) []byte {
	if blob.data == nil {
		return []byte{}
	}
	defer localFreeProc.Call(uintptr(unsafe.Pointer(blob.data)))

	source := unsafe.Slice(blob.data, int(blob.size))
	result := append([]byte(nil), source...)
	if wipe {
		clear(source)
	}
	return result
}

func windowsCallError(operation string, callErr error) error {
	if callErr == nil || errors.Is(callErr, syscall.Errno(0)) {
		callErr = syscall.GetLastError()
	}
	return fmt.Errorf("%s: %w", operation, callErr)
}
