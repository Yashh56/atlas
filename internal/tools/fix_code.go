package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/cliutil"
	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"

	"github.com/Yashh56/atlas/internal/llm"
	"github.com/Yashh56/atlas/internal/session"
	"github.com/Yashh56/atlas/internal/skills"
	"github.com/Yashh56/atlas/internal/state"
)

type sessionResumer interface {
	HasSession() bool
}

// FixCode uses GoAI structured generation to fix build errors.
// It depends on llm.Model (not llm.Client) so it can use GenerateStructured.
type FixCode struct {
	WorkspaceRoot    string
	Model            llm.Model // was: Client llm.Client
	ProviderName     string    // e.g. "mistral", "groq", "openai" — used to skip incompatible paths
	SessionDir       string    // needed to load project.json and build.json
	LastPatchError   string       // set by orchestrator when the previous patch application failed
	ForceIncludeFile string       // always include this file in context (e.g. the file last modified)
	OnStatus         func(string) // optional progress callback for CLI status updates
}

func (f FixCode) reportStatus(msg string) {
	if f.OnStatus != nil {
		f.OnStatus(msg)
	}
}

func (f FixCode) Name() string { return "fix_code" }

// PatchEdit represents a single exact-match replacement inside a file.
type PatchEdit struct {
	OldStr string `json:"old_str"`
	NewStr string `json:"new_str"`
}

// FilePatch groups exact-match replacements for one file.
type FilePatch struct {
	File    string      `json:"file"`
	Patches []PatchEdit `json:"patches"`
}

// FixResponse is the structured output type for the fix-code LLM call.
// GoAI's GenerateObject auto-generates the JSON schema from this struct.
// Models may supply a single (old_str, new_str) pair, multiple edits for one
// file via patches, or edits across multiple files via files.
type FixResponse struct {
	File      string      `json:"file,omitempty"`
	OldStr    string      `json:"old_str,omitempty"`
	NewStr    string      `json:"new_str,omitempty"`
	Patches   []PatchEdit `json:"patches,omitempty"`
	Files     []FilePatch `json:"files,omitempty"`
	Reasoning string      `json:"reasoning"`
}

func (f FixCode) Execute(ctx context.Context, sess *session.Session) (ToolResult, error) {
	start := time.Now()
	f.reportStatus("Reading build log and failing files...")

	// 1. Load skill file. Project-specific override takes precedence, fallback to embedded skill.
	var systemPrompt string
	workspaceSkillPath := filepath.Join(f.WorkspaceRoot, ".atlas", "skills", "fix_build.md")
	if customSkill, err := os.ReadFile(workspaceSkillPath); err == nil && len(customSkill) > 0 {
		systemPrompt = string(customSkill)
	} else {
		systemPrompt = skills.DefaultFixBuildSkill
	}

	// 2. Load context (framework + build log)
	var proj struct {
		Framework *string `json:"framework"`
	}
	if err := state.LoadJSON(f.SessionDir, "project.json", &proj); err != nil {
		return ToolResult{Success: false, Error: "failed to load project state: " + err.Error(), Duration: time.Since(start)}, nil
	}

	var bs struct {
		LogPath string `json:"log_path"`
	}
	if err := state.LoadJSON(f.SessionDir, "build.json", &bs); err != nil {
		return ToolResult{Success: false, Error: "failed to load build state: " + err.Error(), Duration: time.Since(start)}, nil
	}

	framework := "unknown"
	if proj.Framework != nil {
		framework = *proj.Framework
	}

	buildLog := ""
	if bs.LogPath != "" {
		tail, err := ReadTailLines(bs.LogPath, 40)
		if err == nil {
			buildLog = tail
		} else {
			buildLog = "<failed to read build log>"
		}
	} else {
		buildLog = "<no build log path>"
	}

	// 3. Attempt to find all relevant files to include as context
	sourceExts := map[string]bool{
		".go": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
		".json": true, ".vue": true, ".svelte": true, ".py": true,
		".rs": true, ".toml": true, ".yaml": true, ".yml": true,
		".html": true, ".css": true, ".md": true,
	}

	const maxContextBytes = 12000

	var fileContext string
	var primaryFileContext string
	loadedPaths := map[string]bool{}

	// Always load ForceIncludeFile first — this is the file we previously modified,
	// so the model must see its CURRENT state even if the build log points elsewhere.
	if f.ForceIncludeFile != "" {
		if forceAbs, forceRel, err := ResolveWorkspacePath(f.WorkspaceRoot, f.ForceIncludeFile); err == nil {
			header := fmt.Sprintf("\nCurrent contents of %s (file previously modified — read carefully before proposing old_str):\n", filepath.ToSlash(forceRel))
			if budget := contextContentBudget(fileContext, header, maxContextBytes); budget > len(contextTruncSuffix) {
				if content, readErr := readFileBounded(forceAbs, int64(budget)+1); readErr == nil {
					var added bool
					fileContext, added = appendBoundedContext(fileContext, header, string(content), maxContextBytes)
					if added {
						primaryFileContext, _ = appendBoundedContext(primaryFileContext, header, string(content), maxContextBytes)
						loadedPaths[forceAbs] = true
					}
				}
			}
		}
	}

	isCLIAgent := strings.HasPrefix(strings.ToLower(f.ProviderName), "cli:")
	isResumed := false
	if isCLIAgent {
		if r, ok := f.Model.(sessionResumer); ok && r.HasSession() {
			isResumed = true
		}
	}

	filePaths := extractFilePaths(buildLog)
	var filePath string
	var fileAbsPath string
	for _, fp := range filePaths {
		absPath, relPath, err := ResolveWorkspacePath(f.WorkspaceRoot, fp)
		if err != nil {
			continue
		}
		if filePath == "" {
			filePath = filepath.ToSlash(relPath)
			fileAbsPath = absPath
		}
		if loadedPaths[absPath] || len(fileContext) >= maxContextBytes {
			continue
		}
		header := fmt.Sprintf("\nContents of %s:\n", filepath.ToSlash(relPath))
		budget := contextContentBudget(fileContext, header, maxContextBytes)
		if budget <= len(contextTruncSuffix) {
			continue
		}
		contentBytes, err := readFileBounded(absPath, int64(budget)+1)
		if err != nil {
			continue
		}
		var added bool
		fileContext, added = appendBoundedContext(fileContext, header, string(contentBytes), maxContextBytes)
		if added {
			primaryFileContext, _ = appendBoundedContext(primaryFileContext, header, string(contentBytes), maxContextBytes)
			loadedPaths[absPath] = true
		}
	}
	if filePath != "" && loadedPaths[fileAbsPath] {
		absPath := fileAbsPath

		// Skip loading sibling files for CLI agents when the compiler already pinpointed the failing file.
		var entries []os.DirEntry
		var dirErr error
		dirPath := filepath.Dir(absPath)
		isRoot := filepath.Clean(dirPath) == filepath.Clean(f.WorkspaceRoot)
		if !isCLIAgent {
			entries, dirErr = os.ReadDir(dirPath)
		}
		if dirErr == nil {
			for _, entry := range entries {
				if len(fileContext) >= maxContextBytes {
					break
				}
				if entry.Type()&os.ModeSymlink != 0 {
					continue
				}
				if entry.IsDir() {
					// When dirPath is workspace root, do NOT recursively walk subdirectories (src, public, etc.)
					if isRoot {
						continue
					}
					// One level deep — walk into subdirectories to find package files
					// (e.g. utils/utils.go) that the error might originate from.
					skipDir := map[string]bool{
						".git": true, "node_modules": true, ".atlas": true,
						"vendor": true, "dist": true, "build": true, "out": true,
					}
					if skipDir[entry.Name()] {
						continue
					}
					subDir := filepath.Join(dirPath, entry.Name())
					subEntries, subErr := os.ReadDir(subDir)
					if subErr != nil {
						continue
					}
					for _, subEntry := range subEntries {
						if len(fileContext) >= maxContextBytes {
							break
						}
						if subEntry.IsDir() || subEntry.Type()&os.ModeSymlink != 0 {
							continue
						}
						ext := strings.ToLower(filepath.Ext(subEntry.Name()))
						if !sourceExts[ext] {
							continue
						}
						subAbs := filepath.Join(subDir, subEntry.Name())
						relCandidate, relErr := filepath.Rel(f.WorkspaceRoot, subAbs)
						if relErr != nil {
							continue
						}
						resolvedSubAbs, resolvedSubRel, resolveErr := ResolveWorkspacePath(f.WorkspaceRoot, relCandidate)
						if resolveErr != nil || loadedPaths[resolvedSubAbs] {
							continue
						}
						subBytes, readErr := readFileBounded(resolvedSubAbs, 8000)
						if readErr == nil && len(subBytes) < 8000 {
							relSub := filepath.ToSlash(resolvedSubRel)
							var added bool
							fileContext, added = appendBoundedContext(fileContext, fmt.Sprintf("\nContents of %s:\n", relSub), string(subBytes), maxContextBytes)
							if added {
								loadedPaths[resolvedSubAbs] = true
							}
						}
					}
					continue
				}
				ext := strings.ToLower(filepath.Ext(entry.Name()))
				if !sourceExts[ext] {
					continue
				}
				siblingAbs := filepath.Join(dirPath, entry.Name())
				relCandidate, relErr := filepath.Rel(f.WorkspaceRoot, siblingAbs)
				if relErr != nil {
					continue
				}
				resolvedSibAbs, resolvedSibRel, resolveErr := ResolveWorkspacePath(f.WorkspaceRoot, relCandidate)
				if resolveErr != nil || loadedPaths[resolvedSibAbs] {
					continue
				}
				siblingBytes, readErr := readFileBounded(resolvedSibAbs, 8000)
				if readErr == nil && len(siblingBytes) < 8000 {
					relSiblingPath := filepath.ToSlash(resolvedSibRel)
					var added bool
					fileContext, added = appendBoundedContext(fileContext, fmt.Sprintf("\nContents of %s:\n", relSiblingPath), string(siblingBytes), maxContextBytes)
					if added {
						loadedPaths[resolvedSibAbs] = true
					}
				}
			}
		}

		// Always include package.json if this is a JS/TS/config file and we haven't already
		if len(fileContext) < maxContextBytes {
			if pkgJSON, _, pkgPathErr := ResolveWorkspacePath(f.WorkspaceRoot, "package.json"); pkgPathErr == nil && !loadedPaths[pkgJSON] {
				header := "\nContents of package.json:\n"
				if budget := contextContentBudget(fileContext, header, maxContextBytes); budget > len(contextTruncSuffix) {
					if pkgBytes, pkgErr := readFileBounded(pkgJSON, int64(budget)+1); pkgErr == nil {
						var added bool
						fileContext, added = appendBoundedContext(fileContext, header, string(pkgBytes), maxContextBytes)
						if added {
							loadedPaths[pkgJSON] = true
						}
					}
				}
			}
		}
	}

	if primaryFileContext == "" {
		primaryFileContext = fileContext
	}

	var fileTree string
	if !isResumed {
		fileTree = listWorkspaceFiles(f.WorkspaceRoot, 150)
		if fileTree != "" {
			fileTree = "\nProject Files:\n" + fileTree + "\n"
		}
	}

	userPrompt := fmt.Sprintf("Framework: %s\n%s\nBuild Log Excerpt:\n```\n%s\n```\n%s", framework, fileTree, buildLog, fileContext)
	if f.LastPatchError != "" {
		userPrompt += fmt.Sprintf("\n\n⚠️ Previous fix attempt FAILED to apply: %s\nThe old_str you used did not match the file exactly. Study the file contents above carefully and try a different, shorter, more exact old_str.", f.LastPatchError)
	}

	// 4. Call LLM with structured generation — GoAI handles JSON schema enforcement and tool loop.
	// Providers that are known to reject tool calling + JSON mode simultaneously (e.g. Mistral)
	// skip directly to the text-generation fallback to avoid the full timeout cost.
	// Mistral-family providers (mistral, codestral, devstral, pixtral) reject the combination
	// of JSON structured output + tool calling. Skip straight to the text-generation fallback
	// to avoid burning the full 60-second timeout on every fix attempt.
	isMistralFamily := strings.EqualFold(f.ProviderName, "mistral") ||
		strings.HasPrefix(strings.ToLower(f.ProviderName), "codestral") ||
		strings.HasPrefix(strings.ToLower(f.ProviderName), "devstral") ||
		strings.HasPrefix(strings.ToLower(f.ProviderName), "pixtral")
	skipStructured := isMistralFamily || isCLIAgent

	var fix FixResponse
	var usage *provider.Usage
	var genErr error

	doMinimalRetry := func() (FixResponse, *provider.Usage, error) {
		minimalUserPrompt := fmt.Sprintf("Framework: %s\n\nBuild Log Excerpt:\n```\n%s\n```\n%s", framework, buildLog, primaryFileContext)
		retryPrompt := systemPrompt
		if idx := strings.Index(retryPrompt, "Before proposing a fix, you may call any of these read-only tools"); idx != -1 {
			retryPrompt = retryPrompt[:idx]
		}
		retryPrompt += "\n\nIMPORTANT: Output ONLY the raw JSON object, no markdown fences, no explanation. DO NOT CALL ANY TOOLS. YOU MUST OUTPUT THE JSON RESULT IMMEDIATELY.\nYour JSON object MUST conform EXACTLY to this structure:\n{\n  \"file\": \"path to the file to modify\",\n  \"old_str\": \"the exact characters to replace\",\n  \"new_str\": \"the exact characters to replace them with\",\n  \"reasoning\": \"brief explanation of the fix\"\n}"

		retryCtx, retryCancel := context.WithTimeout(ctx, 60*time.Second)
		defer retryCancel()

		tRes, tErr := goai.GenerateText(retryCtx, f.Model,
			goai.WithSystem(retryPrompt),
			goai.WithPrompt(minimalUserPrompt),
			goai.WithMaxSteps(1),
		)
		if tErr != nil {
			return FixResponse{}, nil, fmt.Errorf("token or rate limit exhaustion: %w", tErr)
		}

		raw := strings.TrimSpace(tRes.Text)
		sIdx := strings.Index(raw, "{")
		eIdx := strings.LastIndex(raw, "}")
		if sIdx != -1 && eIdx != -1 && eIdx > sIdx {
			raw = raw[sIdx : eIdx+1]
		}

		var fRes FixResponse
		if pErr := json.Unmarshal([]byte(raw), &fRes); pErr != nil {
			return FixResponse{}, nil, fmt.Errorf("failed to parse minimal retry text as JSON: %w", pErr)
		}
		return fRes, &tRes.TotalUsage, nil
	}

	modelLabel := f.ProviderName
	if f.Model != nil && f.Model.ModelID() != "" {
		modelLabel = f.Model.ModelID()
	}
	llmStatusMsg := func() string {
		if f.LastPatchError != "" {
			return fmt.Sprintf("Retrying %s after patch mismatch...", modelLabel)
		}
		if isResumed {
			return fmt.Sprintf("Resuming %s session with new build errors...", modelLabel)
		}
		return fmt.Sprintf("Waiting for %s to propose a fix...", modelLabel)
	}

	if !skipStructured {
		f.reportStatus(llmStatusMsg())
		llmCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()

		fix, usage, genErr = llm.GenerateStructured[FixResponse](
			llmCtx, f.Model, systemPrompt, userPrompt,
			goai.WithMaxSteps(3),
			goai.WithTools(ToGoAITools(f.WorkspaceRoot)...),
		)
		if genErr != nil {
			if isTokenOrRateLimitError(genErr) {
				fix, usage, genErr = doMinimalRetry()
				if genErr != nil {
					return ToolResult{
						Success:  false,
						Error:    genErr.Error(),
						Duration: time.Since(start),
					}, nil
				}
			} else if strings.Contains(genErr.Error(), "parsing structured output") && strings.Contains(genErr.Error(), "(raw:") {
				// Attempt to recover from a parsing error if the raw output is in the error message
				parts := strings.SplitN(genErr.Error(), "(raw:", 2)
				if len(parts) == 2 {
					rawJSON := strings.TrimSpace(strings.TrimSuffix(parts[1], ")"))
					startIdx := strings.Index(rawJSON, "{")
					endIdx := strings.LastIndex(rawJSON, "}")
					if startIdx != -1 && endIdx != -1 && endIdx > startIdx {
						extracted := rawJSON[startIdx : endIdx+1]
						if parseErr := json.Unmarshal([]byte(extracted), &fix); parseErr == nil {
							genErr = nil
						}
					}
				}
			}
		}
	}

	// Fall back to plain text generation when:
	//  - The provider doesn't support tool calling + JSON mode together (Mistral)
	//  - The structured call failed with a known incompatibility or timeout
	needsFallback := skipStructured || (genErr != nil && (strings.Contains(genErr.Error(), "json mode cannot be combined with tool/function calling") || strings.Contains(strings.ToLower(genErr.Error()), "json mode") || strings.Contains(strings.ToLower(genErr.Error()), "max steps") || strings.Contains(genErr.Error(), "parsing structured output") || strings.Contains(genErr.Error(), "reasoning_content is unsupported") || strings.Contains(genErr.Error(), "reasoning_content") || strings.Contains(genErr.Error(), "context deadline exceeded")))
	if needsFallback {
		f.reportStatus(llmStatusMsg())
		// Use GenerateText to bypass the strict JSON Schema + Tools conflict.
		// Tools are disabled here to avoid provider-specific bugs (like Groq rejecting reasoning_content in tool-call history).
		// We use a clean system prompt to ensure the model doesn't hallucinate tool calls based on the original skill prompt.
		var fallbackPrompt string
		if isResumed {
			fallbackPrompt = `Continue fixing the build. Output ONLY the raw JSON object matching the previously given schema ("files": [{"file", "patches": [{"old_str", "new_str"}]}], "reasoning"). Do not call any tools.`
		} else {
			fallbackPrompt = systemPrompt
			if idx := strings.Index(fallbackPrompt, "Before proposing a fix, you may call any of these read-only tools"); idx != -1 {
				fallbackPrompt = fallbackPrompt[:idx]
			}
			fallbackPrompt += "\n\nIMPORTANT: Output ONLY the raw JSON object, no markdown fences, no explanation. DO NOT CALL ANY TOOLS. YOU MUST OUTPUT THE JSON RESULT IMMEDIATELY.\nFix ALL reported errors across ALL failing files in ONE response using the \"files\" array:\n{\n  \"files\": [\n    {\n      \"file\": \"path/to/file.ext\",\n      \"patches\": [\n        {\"old_str\": \"exact characters to replace\", \"new_str\": \"replacement characters\"}\n      ]\n    }\n  ],\n  \"reasoning\": \"brief explanation of the fix\"\n}\n(Single-file \"file\" + \"patches\" or \"file\" + \"old_str\"/\"new_str\" is also accepted.)"
		}

		fallbackCtx, fallbackCancel := context.WithTimeout(ctx, 60*time.Second)
		defer fallbackCancel()

		textRes, textErr := goai.GenerateText(fallbackCtx, f.Model,
			goai.WithSystem(fallbackPrompt),
			goai.WithPrompt(userPrompt),
			goai.WithMaxSteps(1),
		)
		if textErr != nil {
			if isTokenOrRateLimitError(textErr) {
				var retryErr error
				fix, usage, retryErr = doMinimalRetry()
				if retryErr != nil {
					return ToolResult{
						Success:  false,
						Error:    retryErr.Error(),
						Duration: time.Since(start),
					}, nil
				}
			} else {
				return ToolResult{
					Success:  false,
					Error:    fmt.Sprintf("structured fallback (GenerateText) failed: %v", textErr),
					Duration: time.Since(start),
				}, nil
			}
		} else {
			// Clean markdown fences if the model ignored the instructions
			rawJSON := strings.TrimSpace(textRes.Text)
			startIdx := strings.Index(rawJSON, "{")
			endIdx := strings.LastIndex(rawJSON, "}")
			if startIdx != -1 && endIdx != -1 && endIdx > startIdx {
				rawJSON = rawJSON[startIdx : endIdx+1]
			}

			if parseErr := json.Unmarshal([]byte(rawJSON), &fix); parseErr != nil {
				return ToolResult{
					Success:  false,
					Error:    fmt.Sprintf("failed to parse fallback text as JSON: %v", parseErr),
					Duration: time.Since(start),
				}, nil
			}
			usage = &textRes.TotalUsage
		}
	} else if genErr != nil {
		// Structured generation failed with an unrecognized error — surface it.
		return ToolResult{
			Success:  false,
			Error:    fmt.Sprintf("structured generation failed: %v", genErr),
			Duration: time.Since(start),
		}, nil
	}

	var tu *TokenUsage
	if usage != nil {
		tu = &TokenUsage{
			InputTokens:  usage.InputTokens,
			OutputTokens: usage.OutputTokens,
			TotalTokens:  usage.TotalTokens,
		}
	}

	var filePatches []FilePatch
	if len(fix.Files) > 0 {
		filePatches = fix.Files
	} else if fix.File != "" {
		var edits []PatchEdit
		if len(fix.Patches) > 0 {
			edits = fix.Patches
		} else if fix.OldStr != "" || fix.NewStr != "" {
			edits = []PatchEdit{{OldStr: fix.OldStr, NewStr: fix.NewStr}}
		}
		if len(edits) > 0 {
			filePatches = []FilePatch{{File: fix.File, Patches: edits}}
		}
	}

	if len(filePatches) == 0 {
		if fix.File == "" && len(fix.Files) == 0 {
			errMsg := "LLM did not return a file to modify"
			if fix.Reasoning != "" {
				errMsg += " (Reasoning: " + fix.Reasoning + ")"
			}
			return ToolResult{
				Success:    false,
				Error:      errMsg,
				Duration:   time.Since(start),
				TokenUsage: tu,
			}, nil
		}
		errMsg := "LLM returned an empty old_str and new_str (model declined to propose a fix)"
		if fix.Reasoning != "" {
			errMsg += " (Reasoning: " + fix.Reasoning + ")"
		}
		return ToolResult{
			Success:    false,
			Error:      errMsg,
			TargetFile: fix.File,
			Duration:   time.Since(start),
			TokenUsage: tu,
		}, nil
	}

	snapshots := make([]fileSnapshot, 0, len(filePatches))
	snapIdxByAbs := map[string]int{}
	restoreAll := func() error {
		return restoreSnapshots(snapshots)
	}
	appendRestoreErr := func(msg string, restoreErr error) string {
		if restoreErr != nil {
			return msg + "; rollback incomplete: " + restoreErr.Error()
		}
		return msg
	}

	for _, fp := range filePatches {
		if fp.File == "" || len(fp.Patches) == 0 {
			return ToolResult{
				Success:    false,
				Error:      "LLM returned a file entry with empty file path or patches",
				Duration:   time.Since(start),
				TokenUsage: tu,
			}, nil
		}
		t, rel, err := ResolveWorkspacePath(f.WorkspaceRoot, fp.File)
		if err != nil {
			return ToolResult{
				Success:    false,
				Error:      err.Error(),
				TargetFile: fp.File,
				Duration:   time.Since(start),
				TokenUsage: tu,
			}, nil
		}
		if _, exists := snapIdxByAbs[t]; exists {
			continue
		}
		snap := fileSnapshot{
			absPath:    t,
			sessionDir: f.SessionDir,
			relPath:    filepath.ToSlash(rel),
		}
		info, statErr := os.Stat(t)
		if os.IsNotExist(statErr) {
			snap.exists = false
		} else if statErr != nil {
			return ToolResult{
				Success:    false,
				Error:      fmt.Sprintf("stat %s: %v", fp.File, statErr),
				TargetFile: fp.File,
				Duration:   time.Since(start),
				TokenUsage: tu,
			}, nil
		} else if info.IsDir() {
			return ToolResult{
				Success:    false,
				Error:      fmt.Sprintf("%s is a directory", fp.File),
				TargetFile: fp.File,
				Duration:   time.Since(start),
				TokenUsage: tu,
			}, nil
		} else {
			b, readErr := os.ReadFile(t)
			if readErr != nil {
				return ToolResult{
					Success:    false,
					Error:      fmt.Sprintf("reading %s: %v", fp.File, readErr),
					TargetFile: fp.File,
					Duration:   time.Since(start),
					TokenUsage: tu,
				}, nil
			}
			snap.exists = true
			snap.content = b
			snap.perm = info.Mode().Perm()
			if snap.perm == 0 {
				snap.perm = 0o644
			}
		}

		if f.SessionDir != "" {
			backupPath := filepath.Join(f.SessionDir, "backups", rel)
			bInfo, bStatErr := os.Stat(backupPath)
			if os.IsNotExist(bStatErr) {
				snap.backupPath = backupPath
				snap.backupExists = false
			} else if bStatErr != nil {
				return ToolResult{
					Success:    false,
					Error:      fmt.Sprintf("stat backup for %s: %v", fp.File, bStatErr),
					TargetFile: fp.File,
					Duration:   time.Since(start),
					TokenUsage: tu,
				}, nil
			} else if bInfo.IsDir() {
				return ToolResult{
					Success:    false,
					Error:      fmt.Sprintf("backup path for %s is a directory", fp.File),
					TargetFile: fp.File,
					Duration:   time.Since(start),
					TokenUsage: tu,
				}, nil
			} else {
				bb, bReadErr := os.ReadFile(backupPath)
				if bReadErr != nil {
					return ToolResult{
						Success:    false,
						Error:      fmt.Sprintf("reading backup for %s: %v", fp.File, bReadErr),
						TargetFile: fp.File,
						Duration:   time.Since(start),
						TokenUsage: tu,
					}, nil
				}
				snap.backupPath = backupPath
				snap.backupExists = true
				snap.backupContent = bb
				snap.backupPerm = bInfo.Mode().Perm()
				if snap.backupPerm == 0 {
					snap.backupPerm = 0o644
				}
			}
		}

		snapIdxByAbs[t] = len(snapshots)
		snapshots = append(snapshots, snap)
	}

	// 5. Apply all exact-match edits across all target files atomically
	var targetNames string
	if len(filePatches) > 2 {
		targetNames = fmt.Sprintf("%d files", len(filePatches))
	} else {
		names := make([]string, 0, len(filePatches))
		for _, fp := range filePatches {
			names = append(names, fp.File)
		}
		targetNames = strings.Join(names, ", ")
	}
	f.reportStatus(fmt.Sprintf("Applying patch to %s...", targetNames))
	for _, fp := range filePatches {
		t, _, resolveErr := ResolveWorkspacePath(f.WorkspaceRoot, fp.File)
		snapIdx, hasSnap := snapIdxByAbs[t]
		for i, edit := range fp.Patches {
			if edit.OldStr == "" && edit.NewStr == "" {
				restoreErr := restoreAll()
				errMsg := appendRestoreErr(fmt.Sprintf("%s patch %d contained empty old_str and new_str", fp.File, i+1), restoreErr)
				return ToolResult{
					Success:          false,
					Error:            errMsg,
					TargetFile:       fp.File,
					Duration:         time.Since(start),
					TokenUsage:       tu,
					RecoveryRequired: restoreErr != nil,
				}, nil
			}
			patcher := PatchFile{
				WorkspaceRoot: f.WorkspaceRoot,
				SessionDir:    f.SessionDir,
				Path:          fp.File,
				OldStr:        edit.OldStr,
				NewStr:        edit.NewStr,
			}
			writeRes, err := patcher.Execute(ctx, sess)
			if resolveErr == nil && hasSnap {
				if writeRes.Success || err != nil ||
					strings.HasPrefix(writeRes.Error, "writing ") ||
					strings.HasPrefix(writeRes.Error, "creating ") ||
					strings.HasPrefix(writeRes.Error, "creating directories for ") {
					snapshots[snapIdx].touched = true
				}
			}
			if err != nil {
				restoreErr := restoreAll()
				errMsg := appendRestoreErr(err.Error(), restoreErr)
				return ToolResult{
					Success:          false,
					Error:            errMsg,
					TargetFile:       fp.File,
					Duration:         time.Since(start),
					TokenUsage:       tu,
					RecoveryRequired: restoreErr != nil,
				}, nil
			}
			if !writeRes.Success {
				restoreErr := restoreAll()
				errMsg := appendRestoreErr(writeRes.Error, restoreErr)
				return ToolResult{
					Success:          false,
					Error:            errMsg,
					TargetFile:       fp.File,
					Duration:         time.Since(start),
					TokenUsage:       tu,
					RecoveryRequired: restoreErr != nil,
				}, nil
			}
		}
	}

	// Generate a visual diff
	fileNames := make([]string, 0, len(filePatches))
	for _, fp := range filePatches {
		fileNames = append(fileNames, fp.File)
	}
	diffBuilder := &strings.Builder{}
	diffBuilder.WriteString(fmt.Sprintf("Fixed: %s — %q\n\n", strings.Join(fileNames, ", "), fix.Reasoning))

	for fi, fp := range filePatches {
		if len(filePatches) > 1 {
			if fi > 0 {
				diffBuilder.WriteString("\n")
			}
			diffBuilder.WriteString(cliutil.StyleHighlight.Render(fp.File) + "\n")
		}
		for i, edit := range fp.Patches {
			if len(fp.Patches) > 1 && i > 0 {
				diffBuilder.WriteString("\n")
			}
			for _, line := range strings.Split(edit.OldStr, "\n") {
				diffBuilder.WriteString(cliutil.StyleError.Render(fmt.Sprintf("- %s", line)) + "\n")
			}
			for _, line := range strings.Split(edit.NewStr, "\n") {
				diffBuilder.WriteString(cliutil.StyleSuccess.Render(fmt.Sprintf("+ %s", line)) + "\n")
			}
		}
	}
	output := diffBuilder.String()
	return ToolResult{
		Success:    true,
		Output:     output,
		TargetFile: filePatches[0].File,
		Duration:   time.Since(start),
		TokenUsage: tu,
	}, nil
}

// extractFilePath is a simple heuristic to find a file path in the build log.
func extractFilePath(log string) string {
	paths := extractFilePaths(log)
	if len(paths) > 0 {
		return paths[0]
	}
	return ""
}

func extractFilePaths(log string) []string {
	re := regexp.MustCompile(`([a-zA-Z0-9_\-\.\/\\]+\.(go|ts|tsx|js|jsx|json|py|rs|c|cpp|h))[:(]\d+`)
	all := re.FindAllStringSubmatch(log, -1)
	seen := map[string]bool{}
	var paths []string
	for _, matches := range all {
		if len(matches) <= 1 {
			continue
		}
		p := strings.TrimPrefix(matches[1], ".\\")
		p = strings.TrimPrefix(p, "./")
		norm := filepath.ToSlash(p)
		if !seen[norm] {
			seen[norm] = true
			paths = append(paths, norm)
		}
	}
	return paths
}

func listWorkspaceFiles(root string, maxFiles int) string {
	skipDirs := map[string]bool{
		".git": true, "node_modules": true, ".atlas": true,
		"vendor": true, "dist": true, "build": true, "out": true,
		"__pycache__": true, ".venv": true,
	}
	var files []string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if len(files) >= maxFiles {
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	return strings.Join(files, "\n")
}

type fileSnapshot struct {
	absPath       string
	sessionDir    string
	relPath       string
	touched       bool
	exists        bool
	content       []byte
	perm          os.FileMode
	backupPath    string
	backupExists  bool
	backupContent []byte
	backupPerm    os.FileMode
}

func restoreSnapshots(snapshots []fileSnapshot) error {
	var errs []error
	for _, snap := range snapshots {
		if !snap.touched {
			continue
		}
		targetRestoreFailed := false
		if snap.exists {
			perm := snap.perm
			if perm == 0 {
				perm = 0o644
			}
			if err := os.WriteFile(snap.absPath, snap.content, perm); err != nil {
				targetRestoreFailed = true
				errs = append(errs, fmt.Errorf("restore %s: %w", snap.absPath, err))
			}
		} else {
			if err := os.Remove(snap.absPath); err != nil && !os.IsNotExist(err) {
				targetRestoreFailed = true
				errs = append(errs, fmt.Errorf("remove %s: %w", snap.absPath, err))
			} else if snap.sessionDir != "" && snap.relPath != "" {
				if recErr := RemoveCreatedFileRecord(snap.sessionDir, snap.relPath); recErr != nil {
					errs = append(errs, fmt.Errorf("remove created file record %s: %w", snap.relPath, recErr))
				}
			}
		}
		if snap.backupPath != "" {
			if snap.backupExists {
				perm := snap.backupPerm
				if perm == 0 {
					perm = 0o644
				}
				if err := os.MkdirAll(filepath.Dir(snap.backupPath), 0o755); err != nil {
					errs = append(errs, fmt.Errorf("create backup dir for %s: %w", snap.backupPath, err))
				} else if err := os.WriteFile(snap.backupPath, snap.backupContent, perm); err != nil {
					errs = append(errs, fmt.Errorf("restore backup %s: %w", snap.backupPath, err))
				}
			} else if targetRestoreFailed {
				if _, statErr := os.Stat(snap.backupPath); statErr == nil {
					errs = append(errs, fmt.Errorf("retained recovery backup %s after target restore failed", snap.backupPath))
				} else if !os.IsNotExist(statErr) {
					errs = append(errs, fmt.Errorf("check recovery backup %s after target restore failed: %w", snap.backupPath, statErr))
				}
			} else {
				if err := os.Remove(snap.backupPath); err != nil && !os.IsNotExist(err) {
					errs = append(errs, fmt.Errorf("remove backup %s: %w", snap.backupPath, err))
				}
			}
		}
	}
	return errors.Join(errs...)
}

const (
	contextOpenFence   = "```\n"
	contextCloseFence  = "\n```\n"
	contextTruncSuffix = "\n... [truncated]"
)

func contextContentBudget(current, header string, maxBytes int) int {
	rem := maxBytes - len(current)
	overhead := len(header) + len(contextOpenFence) + len(contextCloseFence)
	if rem <= overhead {
		return 0
	}
	return rem - overhead
}

func readFileBounded(path string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func appendBoundedContext(current, header, content string, maxBytes int) (string, bool) {
	budget := contextContentBudget(current, header, maxBytes)
	if budget <= 0 {
		return current, false
	}
	if len(content) > budget {
		if budget <= len(contextTruncSuffix) {
			return current, false
		}
		content = content[:budget-len(contextTruncSuffix)] + contextTruncSuffix
	}
	return current + header + contextOpenFence + content + contextCloseFence, true
}

func isTokenOrRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "Request too large") ||
		strings.Contains(msg, "Limit 8000") ||
		strings.Contains(msg, "TPM") ||
		strings.Contains(msg, "tokens per minute") ||
		strings.Contains(msg, "Rate limit") ||
		strings.Contains(msg, "rate_limit")
}
