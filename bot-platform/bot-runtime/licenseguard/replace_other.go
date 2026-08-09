//go:build !windows

package licenseguard

import "os"

func replaceProtectedFile(source, destination string) error {
	return os.Rename(source, destination)
}

func syncProtectedDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
