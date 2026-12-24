package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yashh56/atlas/internal/session"
	"github.com/Yashh56/atlas/internal/state"
	"github.com/Yashh56/atlas/internal/tools"
	"github.com/zendev-sh/goai/provider"
)

type fakeLanguageModel struct {
	response      string
	err           error
	toolCallCount int
	maxToolCalls  int
	callCount     int
}

func (f *fakeLanguageModel) ModelID() string { return "fake-model" }

func (f *fakeLanguageModel) DoGenerate(_ context.Context, params provider.GenerateParams) (*provider.GenerateResult, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.callCount++

	if f.toolCallCount > 0 && f.callCount <= f.maxToolCalls {
		return &provider.GenerateResult{
			ToolCalls: []provider.ToolCall{
				{
					ID:    fmt.Sprintf("call_%d", f.callCount),
					Name:  "read_file",
					Input: json.RawMessage(`{"path": "some_file.go"}`),
				},
			},
			FinishReason: provider.FinishToolCalls,
		}, nil
	}

	return &provider.GenerateResult{
		Text:         f.response,
		FinishReason: provider.FinishStop,
	}, nil
}

func (f *fakeLanguageModel) DoStream(_ context.Context, _ provider.GenerateParams) (*provider.StreamResult, error) {
	return nil, nil
}

func TestFixCode_Success(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	fw := "go"
	state.SaveJSON(sessDir, "project.json", map[string]interface{}{
		"framework": fw,
	})

	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("main.go:4: syntax error"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{
		"log_path": logPath,
	})

	os.WriteFile(filepath.Join(ws, "main.go"), []byte("broken code"), 0o644)

	model := &fakeLanguageModel{
		response: `{"file": "main.go", "old_str": "broken code", "new_str": "fixed code", "reasoning": "fixed it"}`,
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got error: %s", res.Error)
	}

	content, err := os.ReadFile(filepath.Join(ws, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "fixed code" {
		t.Errorf("expected 'fixed code', got %q", string(content))
	}
}

func TestFixCode_StructuredGenerationError(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{})
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{})

	model := &fakeLanguageModel{
		err: fmt.Errorf("API rate limit exceeded"),
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if res.Success {
		t.Fatal("expected failure")
	}
	// This is the blank-error bug fix: Error must be non-empty and descriptive
	if res.Error == "" {
		t.Fatal("ToolResult.Error is blank — the blank-error bug is still present")
	}
	if res.Error == "structured generation failed: " {
		t.Fatal("ToolResult.Error has the blank message pattern — fix didn't work")
	}
	t.Logf("Error message (correct): %s", res.Error)
}

func TestFixCode_ModelDeclines(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{})
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{})

	model := &fakeLanguageModel{
		response: `{"file": "", "content": "", "reasoning": "cannot determine the fix"}`,
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if res.Success {
		t.Fatal("expected failure when model declines")
	}
	if res.Error == "" {
		t.Fatal("expected non-empty error when model declines")
	}
	t.Logf("Decline message: %s", res.Error)
}

func TestFixCode_BoundedLoopSuccess(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{})
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{})
	os.WriteFile(filepath.Join(ws, "some_file.go"), []byte("test content"), 0o644)

	model := &fakeLanguageModel{
		response:      `{"file": "some_file.go", "old_str": "test", "new_str": "fixed", "reasoning": "done"}`,
		toolCallCount: 2, // Request 2 tool calls
		maxToolCalls:  2,
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got error: %s", res.Error)
	}
	// Verify it actually called the model 3 times (2 tool calls + 1 final answer)
	if model.callCount != 3 {
		t.Fatalf("expected 3 calls, got %d", model.callCount)
	}
}

func TestFixCode_BoundedLoopTermination(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{})
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{})
	os.WriteFile(filepath.Join(ws, "some_file.go"), []byte("test content"), 0o644)

	model := &fakeLanguageModel{
		response:      `{"file": "some_file.go", "old_str": "test", "new_str": "fixed", "reasoning": "done"}`,
		toolCallCount: 100, // Attempt an infinite loop
		maxToolCalls:  100,
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if res.Success {
		t.Fatalf("expected failure from infinite loop")
	}
	// goai's max steps error
	if res.Error == "" {
		t.Fatalf("expected max steps error, got empty string")
	}
	// The call count shouldn't exceed 8 (3 from GenerateStructured + 5 from GenerateText fallback)
	if model.callCount > 8 {
		t.Fatalf("model was called too many times: %d, maxSteps enforcement failed", model.callCount)
	}
}

func TestFixCode_EmbeddedSkillFallback(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("main.go:4: syntax error"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
	os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nvar x = 1\n"), 0o644)

	model := &fakeLanguageModel{
		response: `{"file": "main.go", "old_str": "var x = 1", "new_str": "var x = 2", "reasoning": "increment x"}`,
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success with embedded skill, got error: %s", res.Error)
	}
}

func TestFixCode_WorkspaceSkillOverride(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	customSkillDir := filepath.Join(ws, ".atlas", "skills")
	os.MkdirAll(customSkillDir, 0o755)
	customSkillPath := filepath.Join(customSkillDir, "fix_build.md")
	os.WriteFile(customSkillPath, []byte("Custom fix build instructions"), 0o644)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("main.go:4: syntax error"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
	os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nvar x = 1\n"), 0o644)

	model := &fakeLanguageModel{
		response: `{"file": "main.go", "old_str": "var x = 1", "new_str": "var x = 2", "reasoning": "increment x"}`,
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success with workspace skill override, got error: %s", res.Error)
	}
}

type fakeInspectModel struct {
	fn func(params provider.GenerateParams) (*provider.GenerateResult, error)
}

func (f *fakeInspectModel) ModelID() string { return "fake-inspect-model" }

func (f *fakeInspectModel) DoGenerate(_ context.Context, params provider.GenerateParams) (*provider.GenerateResult, error) {
	if f.fn != nil {
		return f.fn(params)
	}
	return &provider.GenerateResult{Text: `{"file":"main.go","old_str":"a","new_str":"b"}`, FinishReason: provider.FinishStop}, nil
}

func (f *fakeInspectModel) DoStream(_ context.Context, _ provider.GenerateParams) (*provider.StreamResult, error) {
	return nil, nil
}

func TestFixCode_ContextBudget_SkipsSubdirectoriesInWorkspaceRoot(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "react"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("package.json:2: invalid json"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})

	os.WriteFile(filepath.Join(ws, "package.json"), []byte(`{"name": "root-app"}`), 0o644)

	srcDir := filepath.Join(ws, "src")
	os.MkdirAll(srcDir, 0o755)
	os.WriteFile(filepath.Join(srcDir, "App.tsx"), []byte("UNIQUE_TOKEN_APP_SHOULD_BE_SKIPPED"), 0o644)

	promptSawAppFile := false
	inspectModel := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			for _, m := range params.Messages {
				for _, part := range m.Content {
					if strings.Contains(part.Text, "UNIQUE_TOKEN_APP_SHOULD_BE_SKIPPED") {
						promptSawAppFile = true
					}
				}
			}
			return &provider.GenerateResult{
				Text:         `{"file": "package.json", "old_str": "root-app", "new_str": "fixed-app", "reasoning": "fixed"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         inspectModel,
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got error: %s", res.Error)
	}
	if promptSawAppFile {
		t.Errorf("expected App.tsx in subdirectory to be skipped when target is in root dir, but it was included in prompt")
	}
}

func TestFixCode_TokenOrRateLimitRetry(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "react"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("package.json:2: syntax error"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})

	os.WriteFile(filepath.Join(ws, "package.json"), []byte(`{"name": "test-app"}`), 0o644)

	calls := 0
	inspectModel := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			calls++
			if calls == 1 {
				// First call fails with rate limit / token limit
				return nil, fmt.Errorf("Request too large for model `openai/gpt-oss-120b` on tokens per minute (TPM): Limit 8000, Requested 8500")
			}
			// Second retry call succeeds
			return &provider.GenerateResult{
				Text:         `{"file": "package.json", "old_str": "test-app", "new_str": "fixed-app", "reasoning": "fixed"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         inspectModel,
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success after rate limit retry, got: %s", res.Error)
	}
	if calls != 2 {
		t.Errorf("expected 2 calls (1 failure + 1 minimal retry), got: %d", calls)
	}
}

func TestFixCode_TokenOrRateLimitExhaustion(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "react"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("package.json:2: syntax error"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})

	os.WriteFile(filepath.Join(ws, "package.json"), []byte(`{"name": "test-app"}`), 0o644)

	inspectModel := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			return nil, fmt.Errorf("Request too large: Limit 8000 TPM")
		},
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         inspectModel,
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Success {
		t.Fatalf("expected failure on rate limit exhaustion")
	}
	if !strings.Contains(res.Error, "token or rate limit exhaustion") {
		t.Errorf("expected error to contain 'token or rate limit exhaustion', got: %s", res.Error)
	}
}

func TestFixCode_CLIAgentUsesGenerateText(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("main.go:4: syntax error"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
	os.WriteFile(filepath.Join(ws, "main.go"), []byte("broken code"), 0o644)

	calls := 0
	var gotResponseFormat *provider.ResponseFormat
	var gotToolsLen int
	inspectModel := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			calls++
			gotResponseFormat = params.ResponseFormat
			gotToolsLen = len(params.Tools)
			return &provider.GenerateResult{
				Text:         `{"file": "main.go", "old_str": "broken code", "new_str": "fixed code", "reasoning": "cli agent fix"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	tool := tools.FixCode{
		WorkspaceRoot: ws,
		Model:         inspectModel,
		ProviderName:  "cli:claude",
		SessionDir:    sessDir,
	}

	res, err := tool.Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got error: %s", res.Error)
	}
	if calls != 1 {
		t.Errorf("expected 1 GenerateText call, got %d", calls)
	}
	if gotResponseFormat != nil {
		t.Errorf("expected ResponseFormat == nil (GenerateText path), got %+v", gotResponseFormat)
	}
	if gotToolsLen != 0 {
		t.Errorf("expected 0 tools on GenerateText path, got %d", gotToolsLen)
	}
	content, err := os.ReadFile(filepath.Join(ws, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "fixed code" {
		t.Errorf("expected 'fixed code', got %q", string(content))
	}
}

func TestFixCode_MultiPatchSingleFileAndAtomicRollback(t *testing.T) {
	t.Run("applies all patches in one file", func(t *testing.T) {
		ws := t.TempDir()
		sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
		os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

		state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "react"})
		logPath := filepath.Join(sessDir, "logs", "build.log")
		os.WriteFile(logPath, []byte("src/App.tsx(2,1): error TS2304: Cannot find name 'adadad'."), 0o644)
		state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
		os.MkdirAll(filepath.Join(ws, "src"), 0o755)
		orig := "function App() {\n  adadad\n  returdadan (<div>ok</div>)\n}\n"
		os.WriteFile(filepath.Join(ws, "src", "App.tsx"), []byte(orig), 0o644)

		inspectModel := &fakeInspectModel{
			fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
				return &provider.GenerateResult{
					Text:         `{"file":"src/App.tsx","patches":[{"old_str":"  adadad\n","new_str":""},{"old_str":"returdadan (","new_str":"return ("}],"reasoning":"fix both typos"}`,
					FinishReason: provider.FinishStop,
				}, nil
			},
		}

		res, err := (tools.FixCode{
			WorkspaceRoot: ws,
			Model:         inspectModel,
			ProviderName:  "cli:agy",
			SessionDir:    sessDir,
		}).Execute(context.Background(), &session.Session{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Success {
			t.Fatalf("expected success, got error: %s", res.Error)
		}
		if res.TargetFile != "src/App.tsx" {
			t.Errorf("TargetFile = %q, want src/App.tsx", res.TargetFile)
		}
		got, _ := os.ReadFile(filepath.Join(ws, "src", "App.tsx"))
		want := "function App() {\n  return (<div>ok</div>)\n}\n"
		if string(got) != want {
			t.Errorf("content = %q, want %q", string(got), want)
		}
	})

	t.Run("rolls back atomically if second patch fails", func(t *testing.T) {
		ws := t.TempDir()
		sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
		os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

		state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "react"})
		logPath := filepath.Join(sessDir, "logs", "build.log")
		os.WriteFile(logPath, []byte("src/App.tsx(2,1): error TS2304"), 0o644)
		state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
		os.MkdirAll(filepath.Join(ws, "src"), 0o755)
		orig := "line1\nline2\n"
		os.WriteFile(filepath.Join(ws, "src", "App.tsx"), []byte(orig), 0o644)

		inspectModel := &fakeInspectModel{
			fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
				return &provider.GenerateResult{
					Text:         `{"file":"src/App.tsx","patches":[{"old_str":"line1","new_str":"LINE1"},{"old_str":"missing","new_str":"nope"}],"reasoning":"partial fail"}`,
					FinishReason: provider.FinishStop,
				}, nil
			},
		}

		res, err := (tools.FixCode{
			WorkspaceRoot: ws,
			Model:         inspectModel,
			ProviderName:  "cli:agy",
			SessionDir:    sessDir,
		}).Execute(context.Background(), &session.Session{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Success {
			t.Fatal("expected failure when second patch does not match")
		}
		got, _ := os.ReadFile(filepath.Join(ws, "src", "App.tsx"))
		if string(got) != orig {
			t.Errorf("expected atomic rollback to %q, got %q", orig, string(got))
		}
	})
}

func TestFixCode_MultiFileSingleCallAndAtomicRollback(t *testing.T) {
	t.Run("loads all failing files and applies fixes in one call", func(t *testing.T) {
		ws := t.TempDir()
		sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
		os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)
		os.MkdirAll(filepath.Join(ws, "src"), 0o755)

		state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "react"})
		logPath := filepath.Join(sessDir, "logs", "build.log")
		buildLog := "src/App.tsx(1,1): error TS2304: Cannot find name 'a'.\nsrc/Header.tsx(1,1): error TS2304: Cannot find name 'b'.\nsrc/App.tsx(2,1): error TS2304: duplicate file should dedupe."
		os.WriteFile(logPath, []byte(buildLog), 0o644)
		state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
		os.WriteFile(filepath.Join(ws, "src", "App.tsx"), []byte("const x = a;\n"), 0o644)
		os.WriteFile(filepath.Join(ws, "src", "Header.tsx"), []byte("const y = b;\n"), 0o644)

		calls := 0
		var promptText string
		inspectModel := &fakeInspectModel{
			fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
				calls++
				for _, m := range params.Messages {
					for _, p := range m.Content {
						promptText += p.Text
					}
				}
				return &provider.GenerateResult{
					Text:         `{"files":[{"file":"src/App.tsx","patches":[{"old_str":"const x = a;","new_str":"const x = 1;"}]},{"file":"src/Header.tsx","patches":[{"old_str":"const y = b;","new_str":"const y = 2;"}]}],"reasoning":"fix both files"}`,
					FinishReason: provider.FinishStop,
				}, nil
			},
		}

		res, err := (tools.FixCode{
			WorkspaceRoot: ws,
			Model:         inspectModel,
			ProviderName:  "cli:codex",
			SessionDir:    sessDir,
		}).Execute(context.Background(), &session.Session{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Success {
			t.Fatalf("expected success, got error: %s", res.Error)
		}
		if calls != 1 {
			t.Errorf("expected 1 CLI call, got %d", calls)
		}
		if !strings.Contains(promptText, "Contents of src/App.tsx:") || !strings.Contains(promptText, "Contents of src/Header.tsx:") {
			t.Errorf("expected both failing files in prompt, got:\n%s", promptText)
		}
		appGot, _ := os.ReadFile(filepath.Join(ws, "src", "App.tsx"))
		hdrGot, _ := os.ReadFile(filepath.Join(ws, "src", "Header.tsx"))
		if string(appGot) != "const x = 1;\n" {
			t.Errorf("App.tsx = %q, want const x = 1;", string(appGot))
		}
		if string(hdrGot) != "const y = 2;\n" {
			t.Errorf("Header.tsx = %q, want const y = 2;", string(hdrGot))
		}
	})

	t.Run("rolls back first file atomically if second file patch fails", func(t *testing.T) {
		ws := t.TempDir()
		sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
		os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)
		os.MkdirAll(filepath.Join(ws, "src"), 0o755)

		state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "react"})
		logPath := filepath.Join(sessDir, "logs", "build.log")
		os.WriteFile(logPath, []byte("src/App.tsx(1,1): error TS2304\nsrc/Header.tsx(1,1): error TS2304"), 0o644)
		state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
		os.WriteFile(filepath.Join(ws, "src", "App.tsx"), []byte("orig app\n"), 0o644)
		os.WriteFile(filepath.Join(ws, "src", "Header.tsx"), []byte("orig header\n"), 0o644)

		inspectModel := &fakeInspectModel{
			fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
				return &provider.GenerateResult{
					Text:         `{"files":[{"file":"src/App.tsx","patches":[{"old_str":"orig app","new_str":"MODIFIED"}]},{"file":"src/Header.tsx","patches":[{"old_str":"does not exist","new_str":"nope"}]}],"reasoning":"partial cross-file fail"}`,
					FinishReason: provider.FinishStop,
				}, nil
			},
		}

		res, err := (tools.FixCode{
			WorkspaceRoot: ws,
			Model:         inspectModel,
			ProviderName:  "cli:agy",
			SessionDir:    sessDir,
		}).Execute(context.Background(), &session.Session{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Success {
			t.Fatal("expected failure when second file patch does not match")
		}
		appGot, _ := os.ReadFile(filepath.Join(ws, "src", "App.tsx"))
		hdrGot, _ := os.ReadFile(filepath.Join(ws, "src", "Header.tsx"))
		if string(appGot) != "orig app\n" {
			t.Errorf("expected App.tsx rolled back to orig app, got %q", string(appGot))
		}
		if string(hdrGot) != "orig header\n" {
			t.Errorf("expected Header.tsx unchanged, got %q", string(hdrGot))
		}
	})
}

type fakeResumingModel struct {
	fakeInspectModel
	hasSession bool
}

func (f *fakeResumingModel) HasSession() bool { return f.hasSession }

func TestFixCode_ResumedCLISessionSkipsFullInstructionsAndTree(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)
	os.MkdirAll(filepath.Join(ws, ".atlas", "skills"), 0o755)
	os.WriteFile(filepath.Join(ws, ".atlas", "skills", "fix_build.md"), []byte("FULL_FIX_BUILD_INSTRUCTIONS_MARKER"), 0o644)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("main.go:4: undefined: missingVar"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
	os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nvar x = missingVar\n"), 0o644)
	os.WriteFile(filepath.Join(ws, "other_tree_file.txt"), []byte("other"), 0o644)

	var gotSystem string
	var gotUser string
	model := &fakeResumingModel{
		hasSession: true,
		fakeInspectModel: fakeInspectModel{
			fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
				gotSystem = params.System
				for _, m := range params.Messages {
					for _, p := range m.Content {
						gotUser += p.Text
					}
				}
				return &provider.GenerateResult{
					Text:         `{"files":[{"file":"main.go","patches":[{"old_str":"missingVar","new_str":"42"}]}],"reasoning":"define value"}`,
					FinishReason: provider.FinishStop,
				}, nil
			},
		},
	}

	res, err := (tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		ProviderName:  "cli:claude",
		SessionDir:    sessDir,
	}).Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got error: %s", res.Error)
	}
	if strings.Contains(gotSystem, "FULL_FIX_BUILD_INSTRUCTIONS_MARKER") {
		t.Errorf("expected resumed call to omit full fix_build.md instructions, got system: %q", gotSystem)
	}
	if !strings.Contains(gotSystem, "Continue fixing the build.") {
		t.Errorf("expected compact resumed system prompt, got: %q", gotSystem)
	}
	if strings.Contains(gotUser, "Project Files:") || strings.Contains(gotUser, "other_tree_file.txt") {
		t.Errorf("expected resumed call to omit Project Files tree, got user prompt:\n%s", gotUser)
	}
	if !strings.Contains(gotUser, "undefined: missingVar") {
		t.Errorf("expected resumed call to include build log, got user prompt:\n%s", gotUser)
	}
	if !strings.Contains(gotUser, "Contents of main.go:") || !strings.Contains(gotUser, "var x = missingVar") {
		t.Errorf("expected resumed call to include failing file contents, got user prompt:\n%s", gotUser)
	}

	content, err := os.ReadFile(filepath.Join(ws, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "package main\nvar x = 42\n" {
		t.Errorf("main.go = %q, want %q", string(content), "package main\nvar x = 42\n")
	}
}

func TestFixCode_SkipsTraversalDiagnosticPaths(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "repo")
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	secretPath := filepath.Join(base, "secret.json")
	os.WriteFile(secretPath, []byte(`{"api_key":"SUPER_SECRET_TOKEN_XYZ"}`), 0o644)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("main.go:1: error\n../secret.json:1: bad json"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
	os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nvar x = 1\n"), 0o644)

	var promptText string
	model := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			for _, m := range params.Messages {
				for _, p := range m.Content {
					promptText += p.Text
				}
			}
			return &provider.GenerateResult{
				Text:         `{"file":"main.go","old_str":"var x = 1","new_str":"var x = 2","reasoning":"ok"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	res, err := (tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		ProviderName:  "cli:codex",
		SessionDir:    sessDir,
	}).Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got error: %s", res.Error)
	}
	if strings.Contains(promptText, "SUPER_SECRET_TOKEN_XYZ") {
		t.Fatalf("prompt leaked outside file content:\n%s", promptText)
	}
	if !strings.Contains(promptText, "Contents of main.go:") {
		t.Fatalf("expected main.go contents in prompt, got:\n%s", promptText)
	}
}

func TestFixCode_PrimaryContextBoundedByMaxContextBytes(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("a.go:1: err\nb.go:1: err\nc.go:1: err"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})

	large := strings.Repeat("x", 9000) + "\n"
	os.WriteFile(filepath.Join(ws, "a.go"), []byte("MARKER_A\n"+large), 0o644)
	os.WriteFile(filepath.Join(ws, "b.go"), []byte("MARKER_B\n"+large), 0o644)
	os.WriteFile(filepath.Join(ws, "c.go"), []byte("MARKER_C\n"+large), 0o644)

	var gotUser string
	model := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			for _, m := range params.Messages {
				for _, p := range m.Content {
					gotUser += p.Text
				}
			}
			return &provider.GenerateResult{
				Text:         `{"file":"a.go","old_str":"MARKER_A","new_str":"FIXED_A","reasoning":"ok"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	res, err := (tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		ProviderName:  "cli:codex",
		SessionDir:    sessDir,
	}).Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got error: %s", res.Error)
	}

	idx := strings.Index(gotUser, "\nContents of a.go:\n")
	if idx == -1 {
		t.Fatalf("expected a.go context section in prompt")
	}
	ctxLen := len(gotUser[idx:])
	if ctxLen > 12000 {
		t.Fatalf("file context exceeded maxContextBytes (12000): got %d bytes", ctxLen)
	}
	if !strings.Contains(gotUser, "... [truncated]") {
		t.Fatalf("expected truncation marker for oversized primary context")
	}
}

func TestFixCode_RejectsDirectoryTargetBeforeEdits(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)
	os.MkdirAll(filepath.Join(ws, "adir"), 0o755)
	os.WriteFile(filepath.Join(ws, "main.go"), []byte("orig"), 0o644)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("main.go:1: err"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})

	model := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			return &provider.GenerateResult{
				Text:         `{"files":[{"file":"main.go","patches":[{"old_str":"orig","new_str":"MODIFIED"}]},{"file":"adir","patches":[{"old_str":"","new_str":"nope"}]}],"reasoning":"bad target"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	res, err := (tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		ProviderName:  "cli:agy",
		SessionDir:    sessDir,
	}).Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Success {
		t.Fatal("expected failure when target is a directory")
	}
	if !strings.Contains(res.Error, "is a directory") {
		t.Fatalf("expected directory error, got: %s", res.Error)
	}
	got, _ := os.ReadFile(filepath.Join(ws, "main.go"))
	if string(got) != "orig" {
		t.Fatalf("expected main.go untouched, got %q", string(got))
	}
}

func TestFixCode_RollbackRestoresNewFileAndSessionBackups(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)
	os.MkdirAll(filepath.Join(sessDir, "backups"), 0o755)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("existing.go:1: err"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})

	os.WriteFile(filepath.Join(ws, "existing.go"), []byte("current content"), 0o644)
	priorBackupPath := filepath.Join(sessDir, "backups", "existing.go")
	os.WriteFile(priorBackupPath, []byte("earlier original content"), 0o644)

	model := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			return &provider.GenerateResult{
				Text:         `{"files":[{"file":"existing.go","patches":[{"old_str":"current","new_str":"MODIFIED"}]},{"file":"newfile.go","patches":[{"old_str":"","new_str":"hello world"},{"old_str":"hello","new_str":"hi"},{"old_str":"MISSING","new_str":"fail"}]}],"reasoning":"rollback backup test"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	res, err := (tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		ProviderName:  "cli:agy",
		SessionDir:    sessDir,
	}).Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Success {
		t.Fatal("expected failure on 3rd patch")
	}

	// Newly created file must be removed.
	if _, statErr := os.Stat(filepath.Join(ws, "newfile.go")); !os.IsNotExist(statErr) {
		t.Fatalf("expected newfile.go removed on rollback, stat err = %v", statErr)
	}
	// Intermediate session backup for newfile.go must be removed.
	if _, statErr := os.Stat(filepath.Join(sessDir, "backups", "newfile.go")); !os.IsNotExist(statErr) {
		t.Fatalf("expected intermediate backup for newfile.go removed on rollback, stat err = %v", statErr)
	}
	// Existing file and its earlier backup must be preserved.
	existingGot, _ := os.ReadFile(filepath.Join(ws, "existing.go"))
	if string(existingGot) != "current content" {
		t.Fatalf("existing.go = %q, want %q", string(existingGot), "current content")
	}
	backupGot, _ := os.ReadFile(priorBackupPath)
	if string(backupGot) != "earlier original content" {
		t.Fatalf("prior backup = %q, want %q", string(backupGot), "earlier original content")
	}
}

func TestFixCode_SkipsSymlinkSiblingContext(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	srcDir := filepath.Join(ws, "src")
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}

	outsideFile := filepath.Join(outside, "secret.go")
	if err := os.WriteFile(outsideFile, []byte("package secret\nconst Token = \"SYMLINK_SECRET_MARKER\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(srcDir, "leak.go")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Skipf("symlink creation not permitted: %v", err)
	}

	mainPath := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(mainPath, []byte("package src\nvar x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(srcDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subLinkPath := filepath.Join(subDir, "subleak.go")
	if err := os.Symlink(outsideFile, subLinkPath); err != nil {
		t.Skipf("symlink creation not permitted: %v", err)
	}

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("src/main.go:2: error"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})

	var promptText string
	model := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			for _, m := range params.Messages {
				for _, p := range m.Content {
					promptText += p.Text
				}
			}
			return &provider.GenerateResult{
				Text:         `{"file":"src/main.go","old_str":"var x = 1","new_str":"var x = 2","reasoning":"ok"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	res, err := (tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		ProviderName:  "mistral",
		SessionDir:    sessDir,
	}).Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Success {
		t.Fatalf("expected success, got error: %s", res.Error)
	}
	if strings.Contains(promptText, "SYMLINK_SECRET_MARKER") {
		t.Fatalf("prompt leaked symlinked sibling/subfile content:\n%s", promptText)
	}
	if !strings.Contains(promptText, "Contents of src/main.go:") {
		t.Fatalf("expected src/main.go contents in prompt, got:\n%s", promptText)
	}
}

func TestFixCode_RecoveryRequiredWhenRollbackFails(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	roPath := filepath.Join(ws, "readonly.go")
	if err := os.WriteFile(roPath, []byte("package main\nvar x = 1\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(roPath, 0o644)
	})
	if err := os.WriteFile(roPath, []byte("check"), 0o444); err == nil {
		t.Skip("current user can write to read-only (0444) files")
	}

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("readonly.go:2: error"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})

	model := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			return &provider.GenerateResult{
				Text:         `{"file":"readonly.go","old_str":"var x = 1","new_str":"var x = 2","reasoning":"edit readonly"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	res, err := (tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		ProviderName:  "cli:agy",
		SessionDir:    sessDir,
	}).Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Success {
		t.Fatal("expected failure when writing to read-only file")
	}
	if !res.RecoveryRequired {
		t.Fatalf("expected RecoveryRequired=true when rollback fails, got error: %s", res.Error)
	}
	if !strings.Contains(res.Error, "rollback incomplete") {
		t.Fatalf("expected rollback incomplete error, got: %s", res.Error)
	}
}

func TestFixCode_MultiFileFailureRollsBackOnlyTouchedFiles(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
	os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

	f1 := filepath.Join(ws, "f1.go")
	f2 := filepath.Join(ws, "f2.go")
	f3 := filepath.Join(ws, "f3.go")
	os.WriteFile(f1, []byte("orig1"), 0o644)
	os.WriteFile(f2, []byte("orig2"), 0o644)
	os.WriteFile(f3, []byte("orig3"), 0o644)

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
	logPath := filepath.Join(sessDir, "logs", "build.log")
	os.WriteFile(logPath, []byte("f1.go:1: err"), 0o644)
	state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})

	model := &fakeInspectModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			return &provider.GenerateResult{
				Text:         `{"files":[{"file":"f1.go","patches":[{"old_str":"orig1","new_str":"MOD1"}]},{"file":"f2.go","patches":[{"old_str":"missing","new_str":"MOD2"}]},{"file":"f3.go","patches":[{"old_str":"orig3","new_str":"MOD3"}]}],"reasoning":"partial"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	res, err := (tools.FixCode{
		WorkspaceRoot: ws,
		Model:         model,
		ProviderName:  "cli:agy",
		SessionDir:    sessDir,
	}).Execute(context.Background(), &session.Session{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Success {
		t.Fatal("expected failure on f2 patch")
	}
	if res.RecoveryRequired {
		t.Fatalf("did not expect RecoveryRequired on clean rollback: %s", res.Error)
	}
	for path, want := range map[string]string{f1: "orig1", f2: "orig2", f3: "orig3"} {
		got, _ := os.ReadFile(path)
		if string(got) != want {
			t.Errorf("%s = %q, want %q", filepath.Base(path), string(got), want)
		}
	}
}

func TestFixCode_OnStatusReportsPhases(t *testing.T) {
	t.Run("fresh call reports reading, waiting, and applying patch in order", func(t *testing.T) {
		ws := t.TempDir()
		sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
		os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

		state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
		logPath := filepath.Join(sessDir, "logs", "build.log")
		os.WriteFile(logPath, []byte("main.go:1: err"), 0o644)
		state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
		os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nvar x = 1\n"), 0o644)

		var statuses []string
		model := &fakeLanguageModel{
			response: `{"file":"main.go","old_str":"var x = 1","new_str":"var x = 2","reasoning":"fix"}`,
		}

		res, err := (tools.FixCode{
			WorkspaceRoot: ws,
			Model:         model,
			SessionDir:    sessDir,
			OnStatus: func(msg string) {
				statuses = append(statuses, msg)
			},
		}).Execute(context.Background(), &session.Session{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Success {
			t.Fatalf("expected success, got error: %s", res.Error)
		}
		if len(statuses) != 3 {
			t.Fatalf("expected 3 status updates, got %d: %v", len(statuses), statuses)
		}
		if !strings.Contains(statuses[0], "Reading build log") {
			t.Errorf("statuses[0] = %q, want reading phase", statuses[0])
		}
		if !strings.Contains(statuses[1], "Waiting for fake-model") {
			t.Errorf("statuses[1] = %q, want waiting phase", statuses[1])
		}
		if !strings.Contains(statuses[2], "Applying patch to main.go") {
			t.Errorf("statuses[2] = %q, want applying patch phase", statuses[2])
		}
	})

	t.Run("resumed call reports resuming phase", func(t *testing.T) {
		ws := t.TempDir()
		sessDir := filepath.Join(ws, ".atlas", "sessions", "test_sess")
		os.MkdirAll(filepath.Join(sessDir, "logs"), 0o755)

		state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})
		logPath := filepath.Join(sessDir, "logs", "build.log")
		os.WriteFile(logPath, []byte("main.go:1: err"), 0o644)
		state.SaveJSON(sessDir, "build.json", map[string]interface{}{"log_path": logPath})
		os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nvar x = 1\n"), 0o644)

		var statuses []string
		model := &fakeResumingModel{
			hasSession: true,
			fakeInspectModel: fakeInspectModel{
				fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
					return &provider.GenerateResult{
						Text:         `{"files":[{"file":"main.go","patches":[{"old_str":"var x = 1","new_str":"var x = 2"}]}],"reasoning":"fix"}`,
						FinishReason: provider.FinishStop,
					}, nil
				},
			},
		}

		res, err := (tools.FixCode{
			WorkspaceRoot: ws,
			Model:         model,
			ProviderName:  "cli:claude",
			SessionDir:    sessDir,
			OnStatus: func(msg string) {
				statuses = append(statuses, msg)
			},
		}).Execute(context.Background(), &session.Session{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Success {
			t.Fatalf("expected success, got error: %s", res.Error)
		}
		if len(statuses) != 3 {
			t.Fatalf("expected 3 status updates, got %d: %v", len(statuses), statuses)
		}
		if !strings.Contains(statuses[1], "Resuming ") {
			t.Errorf("statuses[1] = %q, want resuming phase", statuses[1])
		}
	})
}
