//go:build windows

package main

import (
	"crypto/sha256"
	"fmt"

	"golang.org/x/sys/windows"
)

type processLease struct {
	handle windows.Handle
}

func acquireProcessLease(scope, identity string) (*processLease, bool, error) {
	digest := sha256.Sum256([]byte(scope + "\x00" + identity))
	name, err := windows.UTF16PtrFromString(fmt.Sprintf("Global\\KiemThe-LoginProbe-%x", digest[:16]))
	if err != nil {
		return nil, false, err
	}
	// Auto-reset events are binary process leases without thread affinity. A
	// Windows mutex cannot safely be released by a goroutine that migrated to
	// another OS thread.
	handle, createErr := windows.CreateEvent(nil, 0, 1, name)
	if handle == 0 {
		return nil, false, createErr
	}
	result, waitErr := windows.WaitForSingleObject(handle, 0)
	if waitErr != nil {
		_ = windows.CloseHandle(handle)
		return nil, false, waitErr
	}
	if result != windows.WAIT_OBJECT_0 {
		_ = windows.CloseHandle(handle)
		return nil, false, nil
	}
	return &processLease{handle: handle}, true, nil
}

func (lease *processLease) Close() error {
	if lease == nil || lease.handle == 0 {
		return nil
	}
	handle := lease.handle
	lease.handle = 0
	setErr := windows.SetEvent(handle)
	closeErr := windows.CloseHandle(handle)
	if setErr != nil {
		return setErr
	}
	return closeErr
}

func processLeaseInUse(scope, identity string) bool {
	lease, acquired, err := acquireProcessLease(scope, identity)
	if err != nil || !acquired {
		return true
	}
	_ = lease.Close()
	return false
}
