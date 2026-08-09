//go:build !windows

package main

type processLease struct{}

func acquireProcessLease(_, _ string) (*processLease, bool, error) {
	return &processLease{}, true, nil
}

func (*processLease) Close() error {
	return nil
}

func processLeaseInUse(_, _ string) bool {
	return false
}
