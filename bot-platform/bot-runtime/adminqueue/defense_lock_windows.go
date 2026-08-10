//go:build windows

package adminqueue

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
)

const defenseIncidentLockWaitMilliseconds = 5000

// A named mutex serializes publishers from every shard and becomes abandoned
// automatically if its owner dies while holding the critical section.
func acquireDefenseIncidentProcessLock(directory string) (func() error, error) {
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return nil, fmt.Errorf("resolve defense incident directory: %w", err)
	}
	digest := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(absolute))))
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`Local\KiemTheDefenseIncident-%x`, digest[:16]))
	if err != nil {
		return nil, fmt.Errorf("encode defense incident mutex name: %w", err)
	}
	handle, err := windows.CreateMutex(nil, false, name)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return nil, fmt.Errorf("create defense incident mutex: %w", err)
	}
	if handle == 0 {
		return nil, errors.New("create defense incident mutex returned an invalid handle")
	}
	// Win32 mutex ownership belongs to the waiting OS thread, not the goroutine.
	runtime.LockOSThread()
	result, err := windows.WaitForSingleObject(handle, defenseIncidentLockWaitMilliseconds)
	if err != nil {
		runtime.UnlockOSThread()
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("wait for defense incident mutex: %w", err)
	}
	if result != windows.WAIT_OBJECT_0 && result != windows.WAIT_ABANDONED {
		runtime.UnlockOSThread()
		_ = windows.CloseHandle(handle)
		if result == uint32(windows.WAIT_TIMEOUT) {
			return nil, fmt.Errorf("defense incident mutex wait timed out")
		}
		return nil, fmt.Errorf("defense incident mutex wait returned %d", result)
	}
	return func() error {
		releaseErr := windows.ReleaseMutex(handle)
		closeErr := windows.CloseHandle(handle)
		runtime.UnlockOSThread()
		if releaseErr != nil {
			return fmt.Errorf("release defense incident mutex: %w", releaseErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close defense incident mutex: %w", closeErr)
		}
		return nil
	}, nil
}
