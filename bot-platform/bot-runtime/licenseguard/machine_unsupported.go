//go:build !windows

package licenseguard

func collectMachineSignals() (map[string]string, error) {
	return nil, ErrUnsupported
}
