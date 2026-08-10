//go:build !windows

package adminqueue

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	defenseIncidentLockWait  = 5 * time.Second
	defenseIncidentLockStale = 30 * time.Second
	defenseIncidentLockRetry = 10 * time.Millisecond
)

func acquireDefenseIncidentProcessLock(directory string) (func() error, error) {
	path := filepath.Join(directory, DefenseFileName+".lock")
	deadline := time.Now().Add(defenseIncidentLockWait)
	for {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			if closeErr := file.Close(); closeErr != nil {
				_ = os.Remove(path)
				return nil, fmt.Errorf("close defense incident lock: %w", closeErr)
			}
			return func() error {
				err := os.Remove(path)
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("create defense incident lock: %w", err)
		}
		if info, statErr := os.Stat(path); statErr == nil &&
			time.Since(info.ModTime()) >= defenseIncidentLockStale {
			_ = os.Remove(path)
			continue
		}
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("defense incident lock wait timed out")
		}
		time.Sleep(defenseIncidentLockRetry)
	}
}
