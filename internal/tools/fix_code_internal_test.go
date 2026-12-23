package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestoreSnapshots_ReportsErrors(t *testing.T) {
	dir := t.TempDir()
	blockedPath := filepath.Join(dir, "blocked")
	if err := os.MkdirAll(blockedPath, 0o755); err != nil {
		t.Fatal(err)
	}

	err := restoreSnapshots([]fileSnapshot{
		{
			absPath: blockedPath,
			exists:  true,
			content: []byte("original"),
			perm:    0o644,
		},
	})
	if err == nil {
		t.Fatal("expected error when restoring over a directory, got nil")
	}
	if !strings.Contains(err.Error(), "restore ") || !strings.Contains(err.Error(), blockedPath) {
		t.Fatalf("unexpected error message: %v", err)
	}
}
