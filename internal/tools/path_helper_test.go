package tools_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Yashh56/atlas/internal/tools"
)

func TestResolveWorkspacePath(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("rejects parent traversal", func(t *testing.T) {
		if _, _, err := tools.ResolveWorkspacePath(ws, "../outside.txt"); err == nil {
			t.Fatal("expected error for ../outside.txt")
		}
	})

	t.Run("allows valid relative path", func(t *testing.T) {
		abs, rel, err := tools.ResolveWorkspacePath(ws, "src/main.go")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantAbs := filepath.Join(ws, "src", "main.go")
		if abs != wantAbs {
			t.Errorf("abs = %q, want %q", abs, wantAbs)
		}
		if rel != filepath.Join("src", "main.go") {
			t.Errorf("rel = %q, want %q", rel, filepath.Join("src", "main.go"))
		}
	})

	t.Run("allows filename starting with double dot", func(t *testing.T) {
		abs, rel, err := tools.ResolveWorkspacePath(ws, "..foo.go")
		if err != nil {
			t.Fatalf("expected ..foo.go to be allowed, got error: %v", err)
		}
		if rel != "..foo.go" {
			t.Errorf("rel = %q, want ..foo.go", rel)
		}
		if abs != filepath.Join(ws, "..foo.go") {
			t.Errorf("abs = %q, want %q", abs, filepath.Join(ws, "..foo.go"))
		}
	})

	t.Run("rejects symlink escaping workspace", func(t *testing.T) {
		linkPath := filepath.Join(ws, "escape.txt")
		if err := os.Symlink(outsideFile, linkPath); err != nil {
			t.Skipf("symlink creation not permitted: %v", err)
		}
		if _, _, err := tools.ResolveWorkspacePath(ws, "escape.txt"); err == nil {
			t.Fatal("expected error for symlink pointing outside workspace")
		}
	})

	t.Run("rejects new file under symlinked directory escaping workspace", func(t *testing.T) {
		linkDir := filepath.Join(ws, "escape_dir")
		if err := os.Symlink(outside, linkDir); err != nil {
			t.Skipf("symlink creation not permitted: %v", err)
		}
		if _, _, err := tools.ResolveWorkspacePath(ws, "escape_dir/new_file.txt"); err == nil {
			t.Fatal("expected error for new file under symlinked directory pointing outside workspace")
		}
	})

	t.Run("rejects dangling symlink target", func(t *testing.T) {
		dangling := filepath.Join(ws, "link.go")
		if err := os.Symlink(filepath.Join(ws, "missing.go"), dangling); err != nil {
			t.Skipf("symlink creation not permitted: %v", err)
		}
		if _, _, err := tools.ResolveWorkspacePath(ws, "link.go"); err == nil {
			t.Fatal("expected error for dangling symlink link.go")
		}
	})

	t.Run("rejects dangling symlink escaping workspace", func(t *testing.T) {
		dangling := filepath.Join(ws, "..new.go")
		if err := os.Symlink(filepath.Join("..", "outside", "missing.go"), dangling); err != nil {
			t.Skipf("symlink creation not permitted: %v", err)
		}
		if _, _, err := tools.ResolveWorkspacePath(ws, "..new.go"); err == nil {
			t.Fatal("expected error for dangling symlink ..new.go")
		}
	})

	t.Run("rejects path traversing dangling symlink ancestor", func(t *testing.T) {
		danglingDir := filepath.Join(ws, "dead_dir")
		if err := os.Symlink(filepath.Join(outside, "nonexistent_dir"), danglingDir); err != nil {
			t.Skipf("symlink creation not permitted: %v", err)
		}
		if _, _, err := tools.ResolveWorkspacePath(ws, "dead_dir/child/new.go"); err == nil {
			t.Fatal("expected error for path traversing dangling symlink ancestor")
		}
	})
}
