package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func escapesRoot(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ResolveWorkspacePath takes a workspace root and a relative path, and safely
// resolves them into an absolute path, ensuring that the target (including
// resolved symlinks) does not escape the workspace root directory.
// It returns the absolute path, and the cleaned relative path for logging.
func ResolveWorkspacePath(workspaceRoot, targetPath string) (absPath, relPath string, err error) {
	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return "", "", fmt.Errorf("failed to get absolute path for workspace: %w", err)
	}
	absRoot = filepath.Clean(absRoot)

	// Build the absolute target path.
	absTarget, err := filepath.Abs(filepath.Join(absRoot, targetPath))
	if err != nil {
		return "", "", fmt.Errorf("failed to resolve target path: %w", err)
	}
	absTarget = filepath.Clean(absTarget)

	// Lexical check: absTarget must stay strictly within absRoot.
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || escapesRoot(rel) || rel == "." {
		return "", "", fmt.Errorf("path %q attempts to escape workspace root", targetPath)
	}

	// Symlink check: confine the real path (or nearest existing ancestor) to evalRoot.
	evalRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		if os.IsNotExist(err) {
			evalRoot = absRoot
		} else {
			return "", "", fmt.Errorf("failed to resolve workspace root: %w", err)
		}
	}

	evalTarget, err := filepath.EvalSymlinks(absTarget)
	if err == nil {
		evalRel, relErr := filepath.Rel(evalRoot, evalTarget)
		if relErr != nil || escapesRoot(evalRel) || evalRel == "." {
			return "", "", fmt.Errorf("path %q attempts to escape workspace root", targetPath)
		}
		return absTarget, rel, nil
	}
	if !os.IsNotExist(err) {
		return "", "", fmt.Errorf("failed to resolve target path %q: %w", targetPath, err)
	}
	if lInfo, lErr := os.Lstat(absTarget); lErr == nil && lInfo.Mode()&os.ModeSymlink != 0 {
		return "", "", fmt.Errorf("path %q is a dangling symlink", targetPath)
	} else if lErr != nil && !os.IsNotExist(lErr) {
		return "", "", fmt.Errorf("failed to inspect target path %q: %w", targetPath, lErr)
	}

	ancestor := filepath.Dir(absTarget)
	for {
		evalAncestor, aErr := filepath.EvalSymlinks(ancestor)
		if aErr == nil {
			aRel, relErr := filepath.Rel(evalRoot, evalAncestor)
			if relErr != nil || escapesRoot(aRel) {
				return "", "", fmt.Errorf("path %q attempts to escape workspace root", targetPath)
			}
			break
		}
		if !os.IsNotExist(aErr) {
			return "", "", fmt.Errorf("failed to resolve target path %q: %w", targetPath, aErr)
		}
		if lInfo, lErr := os.Lstat(ancestor); lErr == nil && lInfo.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("path %q traverses a dangling symlink", targetPath)
		} else if lErr != nil && !os.IsNotExist(lErr) {
			return "", "", fmt.Errorf("failed to inspect ancestor path for %q: %w", targetPath, lErr)
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			break
		}
		ancestor = parent
	}

	return absTarget, rel, nil
}
