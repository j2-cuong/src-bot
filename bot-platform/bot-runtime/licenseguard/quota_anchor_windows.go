//go:build windows

package licenseguard

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func resolveQuotaAnchorPath(scope string) (string, error) {
	if err := validateQuotaScope(scope); err != nil {
		return "", err
	}
	programData, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", fmt.Errorf("resolve Windows ProgramData: %w", err)
	}
	if programData == "" {
		return "", errors.New("Windows ProgramData path is empty")
	}
	digest := sha256.Sum256([]byte(scope))
	return filepath.Join(programData, "KiemThe", "BotPlatform", "LicenseGuard",
		fmt.Sprintf("quota-%x.anchor", digest[:])), nil
}

func acquireQuotaAnchorLock(scope string) (func() error, error) {
	if err := validateQuotaScope(scope); err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(scope))
	return acquireNamedLicenseMutex(fmt.Sprintf(`Global\KiemTheBotQuotaAnchor-%x`, digest[:16]))
}

type systemBootEnvironmentInformation struct {
	BootIdentifier windows.GUID
	FirmwareType   uint32
	_              uint32
	BootFlags      uint64
}

func sampleMachineClock() (machineClockSample, error) {
	var boot systemBootEnvironmentInformation
	var returned uint32
	if err := windows.NtQuerySystemInformation(windows.SystemBootEnvironmentInformation,
		unsafe.Pointer(&boot), uint32(unsafe.Sizeof(boot)), &returned); err != nil {
		return machineClockSample{}, fmt.Errorf("read Windows boot identifier: %w", err)
	}
	bootIdentifier := boot.BootIdentifier.String()
	if bootIdentifier == "" {
		return machineClockSample{}, errors.New("Windows boot identifier is empty")
	}
	uptime := windows.DurationSinceBoot()
	if uptime <= 0 {
		uptime = time.Millisecond
	}
	return machineClockSample{BootIdentifier: bootIdentifier, Uptime: uptime}, nil
}
