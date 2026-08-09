//go:build windows

package licenseguard

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
)

const licenseMutexWaitMilliseconds = 30_000

// acquireInstallationLock serializes updates to the machine-bound license
// files when several bot shards start or perform their periodic check together.
func acquireInstallationLock(directory string) (func() error, error) {
	canonical := strings.ToLower(filepath.Clean(directory))
	digest := sha256.Sum256([]byte(canonical))
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`Local\KiemTheBotLicense-%x`, digest[:16]))
	if err != nil {
		return nil, fmt.Errorf("encode license mutex name: %w", err)
	}
	handle, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		return nil, fmt.Errorf("create license mutex: %w", err)
	}

	// A Win32 mutex is owned by an OS thread, so the goroutine must not migrate
	// between WaitForSingleObject and ReleaseMutex.
	runtime.LockOSThread()
	result, waitErr := windows.WaitForSingleObject(handle, licenseMutexWaitMilliseconds)
	if waitErr != nil || result != windows.WAIT_OBJECT_0 && result != windows.WAIT_ABANDONED {
		runtime.UnlockOSThread()
		_ = windows.CloseHandle(handle)
		if waitErr != nil {
			return nil, fmt.Errorf("wait for license mutex: %w", waitErr)
		}
		return nil, fmt.Errorf("wait for license mutex returned status %#x", result)
	}

	return func() error {
		releaseErr := windows.ReleaseMutex(handle)
		closeErr := windows.CloseHandle(handle)
		runtime.UnlockOSThread()
		if releaseErr != nil {
			return fmt.Errorf("release license mutex: %w", releaseErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close license mutex: %w", closeErr)
		}
		return nil
	}, nil
}
