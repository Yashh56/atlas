package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/session"
)

const createdFilesRecordName = "created_files.json"

// LoadCreatedFiles returns the workspace-relative paths of files created in sessDir.
// It returns nil, nil if no recovery record exists yet.
func LoadCreatedFiles(sessDir string) ([]string, error) {
	if sessDir == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(sessDir, createdFilesRecordName))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []string
	if err := json.Unmarshal(data, &files); err != nil {
		return nil, err
	}
	return files, nil
}

func saveCreatedFiles(sessDir string, files []string) error {
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(files, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(sessDir, createdFilesRecordName), data, 0o644)
}

// RecordCreatedFile durably records a newly created workspace-relative path in sessDir.
func RecordCreatedFile(sessDir, rel string) error {
	if sessDir == "" {
		return nil
	}
	norm := filepath.ToSlash(filepath.Clean(rel))
	files, err := LoadCreatedFiles(sessDir)
	if err != nil {
		return err
	}
	for _, existing := range files {
		if existing == norm {
			return nil
		}
	}
	files = append(files, norm)
	return saveCreatedFiles(sessDir, files)
}

// RemoveCreatedFileRecord removes rel from the session's created-file recovery record.
func RemoveCreatedFileRecord(sessDir, rel string) error {
	if sessDir == "" {
		return nil
	}
	norm := filepath.ToSlash(filepath.Clean(rel))
	files, err := LoadCreatedFiles(sessDir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(files))
	removed := false
	for _, existing := range files {
		if existing == norm {
			removed = true
			continue
		}
		filtered = append(filtered, existing)
	}
	if !removed {
		return nil
	}
	if len(filtered) == 0 {
		if err := os.Remove(filepath.Join(sessDir, createdFilesRecordName)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return saveCreatedFiles(sessDir, filtered)
}

// PatchFile is a tool that writes content to a file by replacing an exact
// string match. It prevents path traversal out of the workspace root.
type PatchFile struct {
	WorkspaceRoot string
	SessionDir    string
	Path          string // relative to WorkspaceRoot
	OldStr        string
	NewStr        string
}

// Name returns the canonical tool identifier.
func (p PatchFile) Name() string { return "patch_file" }

// Execute validates the path, reads the existing file, safely matches and
// replaces OldStr with NewStr exactly once, and writes it back.
func (p PatchFile) Execute(ctx context.Context, _ *session.Session) (ToolResult, error) {
	start := time.Now()

	// 1. Path safety check.
	targetPath, rel, err := ResolveWorkspacePath(p.WorkspaceRoot, p.Path)
	if err != nil {
		return ToolResult{
			Success:  false,
			Error:    fmt.Sprintf("patch_file: %v", err),
			Duration: time.Since(start),
		}, nil
	}

	// 2. Handle new-file creation: if OldStr is empty and the file doesn't exist yet,
	// treat this as a create request. Must be checked before ReadFile.
	if p.OldStr == "" {
		if _, statErr := os.Stat(targetPath); os.IsNotExist(statErr) {
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				return ToolResult{
					Success:  false,
					Error:    fmt.Sprintf("creating directories for %s: %v", p.Path, err),
					Duration: time.Since(start),
				}, nil
			}
			if p.SessionDir != "" {
				if recErr := RecordCreatedFile(p.SessionDir, filepath.ToSlash(rel)); recErr != nil {
					return ToolResult{
						Success:  false,
						Error:    fmt.Sprintf("recording created file %s: %v", p.Path, recErr),
						Duration: time.Since(start),
					}, nil
				}
			}
			if writeErr := os.WriteFile(targetPath, []byte(p.NewStr), 0o644); writeErr != nil {
				return ToolResult{
					Success:  false,
					Error:    fmt.Sprintf("creating %s: %v", p.Path, writeErr),
					Duration: time.Since(start),
				}, nil
			}
			return ToolResult{
				Success:  true,
				Output:   fmt.Sprintf("Created new file %s", rel),
				Duration: time.Since(start),
			}, nil
		}
	}

	// 3. Read existing content.
	contentBytes, err := os.ReadFile(targetPath)
	if err != nil {
		return ToolResult{
			Success:  false,
			Error:    fmt.Sprintf("reading %s: %v", p.Path, err),
			Duration: time.Since(start),
		}, nil
	}
	content := string(contentBytes)

	// 4. Line Ending Detection & Normalization
	// The LLM often outputs "\n" (LF) regardless of the file's original line endings.
	// If the file uses "\r\n" (CRLF), we must format OldStr and NewStr to match it.
	isCRLF := strings.Contains(content, "\r\n")

	if p.OldStr == "" {
		// File already exists: empty old_str is not allowed for existing files.
		return ToolResult{
			Success:  false,
			Error:    "old_str cannot be empty for an existing file",
			Duration: time.Since(start),
		}, nil
	}

	oldStrNormalized := p.OldStr
	newStrNormalized := p.NewStr

	// First, normalize everything in OldStr/NewStr to standard LF just to be safe from mixed endings
	oldStrNormalized = strings.ReplaceAll(oldStrNormalized, "\r\n", "\n")
	newStrNormalized = strings.ReplaceAll(newStrNormalized, "\r\n", "\n")

	// Then, if the original file is CRLF, convert OldStr/NewStr to CRLF
	if isCRLF {
		oldStrNormalized = strings.ReplaceAll(oldStrNormalized, "\n", "\r\n")
		newStrNormalized = strings.ReplaceAll(newStrNormalized, "\n", "\r\n")
	}

	// 4. Exact-match counting on raw file
	count := strings.Count(content, oldStrNormalized)
	switch {
	case count == 0:
		return ToolResult{
			Success:  false,
			Error:    fmt.Sprintf("old_str not found in file — the model likely paraphrased instead of copying exactly (old_str was: %q)", p.OldStr),
			Duration: time.Since(start),
		}, nil
	case count > 1:
		return ToolResult{
			Success:  false,
			Error:    fmt.Sprintf("old_str found %d times, must be unique — the model's snippet wasn't specific enough (old_str was: %q)", count, p.OldStr),
			Duration: time.Since(start),
		}, nil
	}

	// 5. Apply the patch strictly
	patched := strings.Replace(content, oldStrNormalized, newStrNormalized, 1)

	// 5.5 Snapshot the original file before modifying it for the first time
	if p.SessionDir != "" {
		backupPath := filepath.Join(p.SessionDir, "backups", rel)
		if _, err := os.Stat(backupPath); os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(backupPath), 0o755); err == nil {
				_ = os.WriteFile(backupPath, contentBytes, 0o644)
			}
		}
	}

	// 6. Write back to disk
	if err := os.WriteFile(targetPath, []byte(patched), 0o644); err != nil {
		return ToolResult{
			Success:  false,
			Error:    fmt.Sprintf("writing %s: %v", p.Path, err),
			Duration: time.Since(start),
		}, nil
	}

	output := fmt.Sprintf("Patched %s", rel)
	return ToolResult{
		Success:  true,
		Output:   output,
		Duration: time.Since(start),
	}, nil
}
