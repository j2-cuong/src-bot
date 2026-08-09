//go:build !windows

package licenseguard

import "sync"

var processLicenseMu sync.Mutex

func acquireInstallationLock(string) (func() error, error) {
	processLicenseMu.Lock()
	return func() error {
		processLicenseMu.Unlock()
		return nil
	}, nil
}
