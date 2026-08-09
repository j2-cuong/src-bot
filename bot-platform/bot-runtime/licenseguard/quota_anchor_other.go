//go:build !windows

package licenseguard

func resolveQuotaAnchorPath(string) (string, error) {
	return "", ErrUnsupported
}

func acquireQuotaAnchorLock(string) (func() error, error) {
	return nil, ErrUnsupported
}

func sampleMachineClock() (machineClockSample, error) {
	return machineClockSample{}, ErrUnsupported
}
