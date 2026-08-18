package botlog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigFromEnvironmentAllowsUnlimitedLogArchives(t *testing.T) {
	t.Setenv("BOT_LOG_MAX_FILE_MB", "64")
	t.Setenv("BOT_LOG_MAX_TOTAL_MB", "0")

	config := configFromEnvironment()
	if config.maxTotalBytes != 0 {
		t.Fatalf("maxTotalBytes = %d, want 0 for unlimited retention", config.maxTotalBytes)
	}
	if config.maxFileBytes != 64*1024*1024 {
		t.Fatalf("maxFileBytes = %d, want 64 MiB", config.maxFileBytes)
	}
}

func TestUnlimitedLogArchivesAreNeverDeleted(t *testing.T) {
	directory := t.TempDir()
	archives := []string{
		"bots-20260818-010000.000-001.log",
		"bots-20260818-020000.000-001.log",
		"bots-20260818-030000.000-001.log",
	}
	for _, name := range archives {
		if err := os.WriteFile(filepath.Join(directory, name), []byte("diagnostic log\n"), 0o600); err != nil {
			t.Fatalf("write archive %s: %v", name, err)
		}
	}

	sink := &rotatingSink{directory: directory, maxTotalBytes: 0}
	if err := sink.enforceTotalCapLocked(); err != nil {
		t.Fatalf("enforce unlimited retention: %v", err)
	}
	for _, name := range archives {
		if _, err := os.Stat(filepath.Join(directory, name)); err != nil {
			t.Errorf("archive %s was removed: %v", name, err)
		}
	}
}
