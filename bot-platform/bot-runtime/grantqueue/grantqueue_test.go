package grantqueue

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCompletedReadsRequestIDFromFirstColumn(t *testing.T) {
	directory := t.TempDir()
	queue, err := Open(directory)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	content := "RequestId\tRoleName\tItem\tGiven\n" +
		"request-1\tQuachTinh\t18,1,85,1\t5\n" +
		"request-2\tHoangDung\t18,1,91,1\t1\n"
	if err := os.WriteFile(filepath.Join(directory, doneFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	if !queue.Completed("request-2") {
		t.Fatal("Completed() = false for a request ID present in the first column")
	}
	if queue.Completed("request") {
		t.Fatal("Completed() matched a partial request ID")
	}
	if queue.Completed("missing-request") {
		t.Fatal("Completed() = true for a missing request ID")
	}
}
