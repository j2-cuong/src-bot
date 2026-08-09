//go:build windows

package licenseguard

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const rawSMBIOSProvider = 0x424d5352 // "RSMB" as a little-endian DWORD.

var getSystemFirmwareTable = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemFirmwareTable")

func collectMachineSignals() (map[string]string, error) {
	signals := make(map[string]string, 3)
	var problems []error
	if value, err := readMachineGUID(); err == nil {
		signals["machine_guid"] = hashMachineSignal("machine_guid", value)
	} else {
		problems = append(problems, fmt.Errorf("machine_guid: %w", err))
	}
	if value, err := readSMBIOSUUID(); err == nil {
		signals["smbios_uuid"] = hashMachineSignal("smbios_uuid", value)
	} else {
		problems = append(problems, fmt.Errorf("smbios_uuid: %w", err))
	}
	if value, err := readSystemVolumeSerial(); err == nil {
		signals["system_volume_serial"] = hashMachineSignal("system_volume_serial", value)
	} else {
		problems = append(problems, fmt.Errorf("system_volume_serial: %w", err))
	}
	if err := validateSignals(signals); err != nil {
		return nil, fmt.Errorf("collect stable machine identity (%v): %w", errors.Join(problems...), err)
	}
	return signals, nil
}

func readMachineGUID() (string, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`,
		registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return "", err
	}
	defer key.Close()
	value, _, err := key.GetStringValue("MachineGuid")
	if err != nil {
		return "", err
	}
	value = normalizeIdentifier(value)
	if value == "" {
		return "", errors.New("MachineGuid is empty")
	}
	return value, nil
}

func readSMBIOSUUID() (string, error) {
	size, _, callErr := getSystemFirmwareTable.Call(rawSMBIOSProvider, 0, 0, 0)
	if size == 0 {
		return "", windowsCallError("GetSystemFirmwareTable(size)", callErr)
	}
	buffer := make([]byte, int(size))
	written, _, callErr := getSystemFirmwareTable.Call(rawSMBIOSProvider, 0,
		uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if written == 0 {
		return "", windowsCallError("GetSystemFirmwareTable(data)", callErr)
	}
	if written > uintptr(len(buffer)) {
		return "", errors.New("GetSystemFirmwareTable returned an invalid size")
	}
	return parseSMBIOSSystemUUID(buffer[:written])
}

func parseSMBIOSSystemUUID(raw []byte) (string, error) {
	if len(raw) < 8 {
		return "", errors.New("raw SMBIOS header is truncated")
	}
	tableLength := int(binary.LittleEndian.Uint32(raw[4:8]))
	if tableLength <= 0 || tableLength > len(raw)-8 {
		return "", errors.New("raw SMBIOS table length is invalid")
	}
	table := raw[8 : 8+tableLength]
	for offset := 0; offset+4 <= len(table); {
		structureType := table[offset]
		formattedLength := int(table[offset+1])
		if formattedLength < 4 || offset+formattedLength > len(table) {
			return "", errors.New("SMBIOS structure is truncated")
		}
		if structureType == 1 && formattedLength >= 25 {
			uuid := table[offset+8 : offset+24]
			if !allBytes(uuid, 0x00) && !allBytes(uuid, 0xff) {
				return hex.EncodeToString(uuid), nil
			}
		}
		next := offset + formattedLength
		for next+1 < len(table) && (table[next] != 0 || table[next+1] != 0) {
			next++
		}
		if next+1 >= len(table) {
			return "", errors.New("SMBIOS string table is not terminated")
		}
		offset = next + 2
		if structureType == 127 {
			break
		}
	}
	return "", errors.New("SMBIOS system UUID is unavailable")
}

func readSystemVolumeSerial() (string, error) {
	windowsDirectory, err := windows.GetWindowsDirectory()
	if err != nil {
		return "", err
	}
	volume := filepath.VolumeName(windowsDirectory)
	if len(volume) != 2 || volume[1] != ':' {
		return "", fmt.Errorf("cannot resolve Windows system volume from %q", windowsDirectory)
	}
	root, err := windows.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return "", err
	}
	var serial uint32
	if err := windows.GetVolumeInformation(root, nil, 0, &serial, nil, nil, nil, 0); err != nil {
		return "", err
	}
	return fmt.Sprintf("%08x", serial), nil
}

func normalizeIdentifier(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.Trim(value, "{}")
	return strings.ReplaceAll(value, "-", "")
}

func allBytes(value []byte, expected byte) bool {
	for _, current := range value {
		if current != expected {
			return false
		}
	}
	return true
}

func windowsCallError(operation string, callErr error) error {
	if callErr == nil || errors.Is(callErr, windows.ERROR_SUCCESS) {
		callErr = windows.GetLastError()
	}
	return fmt.Errorf("%s: %w", operation, callErr)
}
