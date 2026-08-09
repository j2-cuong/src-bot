//go:build !windows

package main

import "os"

func replaceDesiredStateFile(source, destination string) error {
	return os.Rename(source, destination)
}
