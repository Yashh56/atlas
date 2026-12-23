package tools

import (
	"bytes"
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
			touched: true,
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

func TestRestoreSnapshots_RetainsBackupWhenTargetRestoreFails(t *testing.T) {
	dir := t.TempDir()
	blockedPath := filepath.Join(dir, "blocked")
	if err := os.MkdirAll(blockedPath, 0o755); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(dir, "backup.bak")
	backupData := []byte("recovery data")
	if err := os.WriteFile(backupPath, backupData, 0o644); err != nil {
		t.Fatal(err)
	}

	err := restoreSnapshots([]fileSnapshot{
		{
			absPath:      blockedPath,
			touched:      true,
			exists:       true,
			content:      []byte("original"),
			perm:         0o644,
			backupPath:   backupPath,
			backupExists: false,
		},
	})
	if err == nil {
		t.Fatal("expected error when restoring over a directory, got nil")
	}
	if !strings.Contains(err.Error(), "retained recovery backup") || !strings.Contains(err.Error(), backupPath) {
		t.Fatalf("expected error mentioning retained backup %s, got: %v", backupPath, err)
	}
	got, readErr := os.ReadFile(backupPath)
	if readErr != nil {
		t.Fatalf("expected recovery backup to be retained on disk, got error: %v", readErr)
	}
	if !bytes.Equal(got, backupData) {
		t.Fatalf("backup content = %q, want %q", got, backupData)
	}
}

func TestRestoreSnapshots_DoesNotReportMissingBackupWhenTargetRestoreFails(t *testing.T) {
	dir := t.TempDir()
	blockedPath := filepath.Join(dir, "blocked")
	if err := os.MkdirAll(blockedPath, 0o755); err != nil {
		t.Fatal(err)
	}
	missingBackup := filepath.Join(dir, "does-not-exist.bak")

	err := restoreSnapshots([]fileSnapshot{
		{
			absPath:      blockedPath,
			touched:      true,
			exists:       true,
			content:      []byte("original"),
			perm:         0o644,
			backupPath:   missingBackup,
			backupExists: false,
		},
	})
	if err == nil {
		t.Fatal("expected error when restoring over a directory, got nil")
	}
	if !strings.Contains(err.Error(), "restore ") || !strings.Contains(err.Error(), blockedPath) {
		t.Fatalf("expected target restore error, got: %v", err)
	}
	if strings.Contains(err.Error(), "retained recovery backup") || strings.Contains(err.Error(), missingBackup) {
		t.Fatalf("did not expect missing backup to be reported as retained, got: %v", err)
	}
}

func TestReadFileBounded(t *testing.T) {
	dir := t.TempDir()
	largePath := filepath.Join(dir, "large.txt")
	content := bytes.Repeat([]byte("A"), 100*1024)
	if err := os.WriteFile(largePath, content, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := readFileBounded(largePath, 1024)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1024 {
		t.Fatalf("len(got) = %d, want 1024", len(got))
	}
	if !bytes.Equal(got, content[:1024]) {
		t.Fatalf("bounded read did not match file prefix")
	}

	smallPath := filepath.Join(dir, "small.txt")
	small := []byte("hello")
	if err := os.WriteFile(smallPath, small, 0o644); err != nil {
		t.Fatal(err)
	}
	gotSmall, err := readFileBounded(smallPath, 1024)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(gotSmall, small) {
		t.Fatalf("got %q, want %q", gotSmall, small)
	}

	gotZero, err := readFileBounded(largePath, 0)
	if err != nil {
		t.Fatalf("unexpected error for maxBytes=0: %v", err)
	}
	if len(gotZero) != 0 {
		t.Fatalf("expected empty slice for maxBytes=0, got %d bytes", len(gotZero))
	}
}

func TestRestoreSnapshots_RemovesCreatedFileAndRecord(t *testing.T) {
	ws := t.TempDir()
	sessDir := t.TempDir()
	created := filepath.Join(ws, "newfile.go")
	if err := os.WriteFile(created, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecordCreatedFile(sessDir, "newfile.go"); err != nil {
		t.Fatal(err)
	}

	err := restoreSnapshots([]fileSnapshot{
		{
			absPath:    created,
			sessionDir: sessDir,
			relPath:    "newfile.go",
			touched:    true,
			exists:     false,
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, statErr := os.Stat(created); !os.IsNotExist(statErr) {
		t.Fatalf("expected created file removed, stat err = %v", statErr)
	}
	files, loadErr := LoadCreatedFiles(sessDir)
	if loadErr != nil {
		t.Fatalf("LoadCreatedFiles failed: %v", loadErr)
	}
	if len(files) != 0 {
		t.Fatalf("expected created_files.json entry removed, got %v", files)
	}
}

func TestRestoreSnapshots_SkipsUntouchedSnapshots(t *testing.T) {
	ws := t.TempDir()
	sessDir := t.TempDir()

	existing := filepath.Join(ws, "existing.go")
	if err := os.WriteFile(existing, []byte("external modification"), 0o644); err != nil {
		t.Fatal(err)
	}
	created := filepath.Join(ws, "untouched_new.go")
	if err := os.WriteFile(created, []byte("should remain"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecordCreatedFile(sessDir, "untouched_new.go"); err != nil {
		t.Fatal(err)
	}

	err := restoreSnapshots([]fileSnapshot{
		{
			absPath: existing,
			touched: false,
			exists:  true,
			content: []byte("snapshot original"),
			perm:    0o644,
		},
		{
			absPath:    created,
			sessionDir: sessDir,
			relPath:    "untouched_new.go",
			touched:    false,
			exists:     false,
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got, _ := os.ReadFile(existing); string(got) != "external modification" {
		t.Fatalf("untouched existing file was overwritten: %q", string(got))
	}
	if got, _ := os.ReadFile(created); string(got) != "should remain" {
		t.Fatalf("untouched new file was removed or modified: %q", string(got))
	}
	files, loadErr := LoadCreatedFiles(sessDir)
	if loadErr != nil {
		t.Fatalf("LoadCreatedFiles failed: %v", loadErr)
	}
	if len(files) != 1 || files[0] != "untouched_new.go" {
		t.Fatalf("expected untouched created file record preserved, got %v", files)
	}
}
