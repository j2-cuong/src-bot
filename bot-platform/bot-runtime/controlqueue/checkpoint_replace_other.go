//go:build !windows

package controlqueue

import (
	"os"
)

func replaceCheckpointFile(source, destination string) error {
	return os.Rename(source, destination)
}

func syncCheckpointDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
