//go:build windows

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

const machineBotCapMaximum uint32 = 960

type machineBotCapMarker struct {
	scope   string
	maxBots uint32
	handle  windows.Handle
}

var (
	machineBotCapMu     sync.Mutex
	machineBotCapActive *machineBotCapMarker
)

func ensureMachineBotCap(scope string, maxBots uint32) error {
	if scope == "" || maxBots > machineBotCapMaximum {
		return errors.New("machine bot cap identity is invalid")
	}
	machineBotCapMu.Lock()
	defer machineBotCapMu.Unlock()
	if machineBotCapActive != nil {
		if machineBotCapActive.scope != scope || machineBotCapActive.maxBots != maxBots {
			return fmt.Errorf("machine bot cap changed from %s/%d to %s/%d",
				machineBotCapActive.scope, machineBotCapActive.maxBots, scope, maxBots)
		}
		return nil
	}

	configLease, err := acquireMachineBotCapConfigLease(scope)
	if err != nil {
		return err
	}
	defer configLease.Close()

	foundCap, handle, err := findMachineBotCapMarker(scope)
	if err != nil {
		return err
	}
	if handle != 0 && foundCap != maxBots {
		_ = windows.CloseHandle(handle)
		return fmt.Errorf("machine bot cap is already %d, requested %d", foundCap, maxBots)
	}
	if handle == 0 {
		handle, err = createMachineBotCapMarker(scope, maxBots)
		if err != nil {
			return err
		}
	}
	machineBotCapActive = &machineBotCapMarker{scope: scope, maxBots: maxBots, handle: handle}
	return nil
}

func acquireMachineBotCapConfigLease(scope string) (*processLease, error) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		lease, acquired, err := acquireProcessLease("machine-bot-cap-config", scope)
		if err != nil {
			return nil, fmt.Errorf("acquire machine bot cap config lease: %w", err)
		}
		if acquired {
			return lease, nil
		}
		if !time.Now().Before(deadline) {
			return nil, errors.New("machine bot cap config lease is busy")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func findMachineBotCapMarker(scope string) (uint32, windows.Handle, error) {
	var foundCap uint32
	var foundHandle windows.Handle
	for candidate := uint32(0); candidate <= machineBotCapMaximum; candidate++ {
		name, err := windows.UTF16PtrFromString(machineBotCapObjectName(scope, candidate))
		if err != nil {
			if foundHandle != 0 {
				_ = windows.CloseHandle(foundHandle)
			}
			return 0, 0, err
		}
		handle, openErr := windows.OpenEvent(windows.SYNCHRONIZE, false, name)
		if errors.Is(openErr, windows.ERROR_FILE_NOT_FOUND) {
			continue
		}
		if openErr != nil {
			if foundHandle != 0 {
				_ = windows.CloseHandle(foundHandle)
			}
			return 0, 0, fmt.Errorf("open machine bot cap marker %d: %w", candidate, openErr)
		}
		if foundHandle != 0 {
			_ = windows.CloseHandle(foundHandle)
			_ = windows.CloseHandle(handle)
			return 0, 0, errors.New("multiple machine bot cap markers are active")
		}
		foundCap = candidate
		foundHandle = handle
	}
	return foundCap, foundHandle, nil
}

func createMachineBotCapMarker(scope string, maxBots uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(machineBotCapObjectName(scope, maxBots))
	if err != nil {
		return 0, err
	}
	handle, err := windows.CreateEvent(nil, 1, 0, name)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return 0, fmt.Errorf("create machine bot cap marker: %w", err)
	}
	if handle == 0 {
		return 0, errors.New("CreateEvent returned an invalid machine bot cap handle")
	}
	return handle, nil
}

func machineBotCapObjectName(scope string, maxBots uint32) string {
	digest := sha256.Sum256([]byte(scope + "\x00" + strconv.FormatUint(uint64(maxBots), 10)))
	return fmt.Sprintf("Global\\KiemThe-LoginProbe-Cap-%x", digest[:16])
}

func closeMachineBotCap() {
	machineBotCapMu.Lock()
	defer machineBotCapMu.Unlock()
	if machineBotCapActive == nil {
		return
	}
	_ = windows.CloseHandle(machineBotCapActive.handle)
	machineBotCapActive = nil
}
