package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yashh56/atlas/internal/config"
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/session"
	"github.com/Yashh56/atlas/internal/state"
	"github.com/Yashh56/atlas/internal/tools"
	"github.com/Yashh56/atlas/internal/workspace"
	keyring "github.com/zalando/go-keyring"
	"github.com/zendev-sh/goai/provider"
)

type mockLLMModel struct {
	fn func(params provider.GenerateParams) (*provider.GenerateResult, error)
}

func (m *mockLLMModel) ModelID() string { return "mock-llm" }

func (m *mockLLMModel) DoGenerate(_ context.Context, params provider.GenerateParams) (*provider.GenerateResult, error) {
	if m.fn != nil {
		return m.fn(params)
	}
	return &provider.GenerateResult{Text: "{}", FinishReason: provider.FinishStop}, nil
}

func (m *mockLLMModel) DoStream(_ context.Context, _ provider.GenerateParams) (*provider.StreamResult, error) {
	return nil, nil
}

func TestExecuteBuildLoop_PreflightMissingNodeModules_FailsOnInstallError(t *testing.T) {
	tempDir := t.TempDir()
	sessDir := t.TempDir()

	_ = os.WriteFile(filepath.Join(tempDir, "package.json"), []byte(`{"name": "test-pkg", "scripts": {"build": "nonexistent_build_cmd_xyz"}}`), 0644)
	ws := &workspace.Workspace{Root: tempDir, Exists: true}
	sess := session.New(tempDir)
	planner := NewPlanner("deploy")
	llm := &mockLLMModel{}

	opts := RunOptions{JSONMode: true}
	err := executeBuildLoop(context.Background(), ws, sess, sessDir, planner, llm, nil, "react", "invalid_pm_binary_xyz", "railway", opts)
	if err == nil {
		t.Fatal("expected error due to invalid package manager install, got nil")
	}
	if !strings.Contains(err.Error(), "failed to install dependencies") {
		t.Errorf("expected 'failed to install dependencies', got: %v", err)
	}
}

func TestExecuteBuildLoop_PreflightNodeModulesExists_SkipsPreflightInstall(t *testing.T) {
	tempDir := t.TempDir()
	sessDir := t.TempDir()

	_ = os.WriteFile(filepath.Join(tempDir, "package.json"), []byte(`{"name": "test-pkg", "scripts": {"build": "nonexistent_build_cmd_xyz"}}`), 0644)
	_ = os.Mkdir(filepath.Join(tempDir, "node_modules"), 0755)

	ws := &workspace.Workspace{Root: tempDir, Exists: true}
	sess := session.New(tempDir)
	planner := NewPlanner("deploy")
	llm := &mockLLMModel{}

	opts := RunOptions{JSONMode: true}
	// invalid_pm_binary_xyz would fail if install was attempted. Because node_modules exists, it skips preflight install.
	err := executeBuildLoop(context.Background(), ws, sess, sessDir, planner, llm, nil, "react", "invalid_pm_binary_xyz", "railway", opts)
	if err == nil {
		t.Fatal("expected build failure, got nil")
	}
	// The error should be from run_build_command failing, NOT from "failed to install dependencies"
	if strings.Contains(err.Error(), "failed to install dependencies") {
		t.Errorf("expected preflight install to be skipped, but it failed on dependency install: %v", err)
	}
}

func TestExecuteBuildLoop_Ceiling_MaxTotalBuildAttempts(t *testing.T) {
	tempDir := t.TempDir()
	sessDir := t.TempDir()

	ws := &workspace.Workspace{Root: tempDir, Exists: true}
	sess := session.New(tempDir)
	planner := NewPlanner("deploy")

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "react"})

	dummyFile := filepath.Join(tempDir, "app.js")
	_ = os.WriteFile(dummyFile, []byte("const x = 0;"), 0644)

	callCount := 0
	llm := &mockLLMModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			callCount++
			// Return a patch that modifies app.js each time so the build error signature is different
			content := fmt.Sprintf(`{"file": "app.js", "old_str": "const x = %d;", "new_str": "const x = %d;", "reasoning": "fix"}`, callCount-1, callCount)
			return &provider.GenerateResult{
				Text:         content,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	commitSHA := "abc1234"
	opts := RunOptions{JSONMode: true}

	err := executeBuildLoop(context.Background(), ws, sess, sessDir, planner, llm, &commitSHA, "react", "npm", "railway", opts)
	if err == nil {
		t.Fatal("expected ceiling error, got nil")
	}
	if !strings.Contains(err.Error(), "maximum total build attempts (5)") {
		t.Errorf("expected error containing 'maximum total build attempts (5)', got: %v", err)
	}
	if planner.CurrentStep != "escalated" {
		t.Errorf("expected planner step 'escalated', got: %s", planner.CurrentStep)
	}
}

func TestExecuteBuildLoop_Ceiling_FixAttemptsExhaustedNoPatch(t *testing.T) {
	tempDir := t.TempDir()
	sessDir := t.TempDir()

	ws := &workspace.Workspace{Root: tempDir, Exists: true}
	sess := session.New(tempDir)
	planner := NewPlanner("deploy")

	state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "react"})

	llm := &mockLLMModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			// Fail or return invalid output so patch is never applied
			return &provider.GenerateResult{
				Text:         `{"file": "nonexistent.js", "old_str": "missing", "new_str": "fixed"}`,
				FinishReason: provider.FinishStop,
			}, nil
		},
	}

	commitSHA := "abc1234"
	opts := RunOptions{JSONMode: true}

	err := executeBuildLoop(context.Background(), ws, sess, sessDir, planner, llm, &commitSHA, "react", "npm", "railway", opts)
	if err == nil {
		t.Fatal("expected fix attempts exhausted error, got nil")
	}
	if !strings.Contains(err.Error(), "exhausted fix attempts") {
		t.Errorf("expected error containing 'exhausted fix attempts', got: %v", err)
	}
	if planner.CurrentStep != "escalated" {
		t.Errorf("expected planner step 'escalated', got: %s", planner.CurrentStep)
	}
}

func TestExecuteBuildLoop_CancelledBuildReturnsContextCanceled(t *testing.T) {
	tempDir := t.TempDir()
	sessDir := t.TempDir()

	_ = os.WriteFile(filepath.Join(tempDir, "package.json"), []byte(`{"name": "test-pkg", "scripts": {"build": "echo ok"}}`), 0644)
	_ = os.Mkdir(filepath.Join(tempDir, "node_modules"), 0755)

	ws := &workspace.Workspace{Root: tempDir, Exists: true}
	sess := session.New(tempDir)
	planner := NewPlanner("deploy")

	llmCalled := false
	llm := &mockLLMModel{
		fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
			llmCalled = true
			return &provider.GenerateResult{Text: "{}", FinishReason: provider.FinishStop}, nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	opts := RunOptions{JSONMode: true}
	err := executeBuildLoop(ctx, ws, sess, sessDir, planner, llm, nil, "react", "npm", "railway", opts)
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if llmCalled {
		t.Error("expected FixCode / LLM not to be invoked on cancelled context")
	}
	if retry, ok := planner.Retries["fix_and_rebuild"]; ok && retry.Count > 0 {
		t.Errorf("expected no retry recorded on cancelled context, got count %d", retry.Count)
	}
}

func TestExecuteAnalyzeAndValidate_RenderGitValidateFailureHalts(t *testing.T) {
	tempDir := t.TempDir()
	sessDir := t.TempDir()

	// Create a minimal package.json and a git repo with NO remote.
	// Render requires a git repository with a remote, so GitValidate returns Success: false.
	_ = os.WriteFile(filepath.Join(tempDir, "package.json"), []byte(`{"name": "test-pkg"}`), 0644)

	ws := &workspace.Workspace{Root: tempDir, GitRoot: tempDir, Exists: true}
	sess := session.New(tempDir)
	planner := NewPlanner("deploy")

	_, _, _, _, err := executeAnalyzeAndValidate(context.Background(), ws, sess, sessDir, planner, "render", RunOptions{JSONMode: true})
	if err == nil {
		t.Fatal("expected error when GitValidate fails for render, got nil")
	}
	if !strings.Contains(err.Error(), "git validation failed") {
		t.Errorf("expected 'git validation failed' error, got: %v", err)
	}
	found := false
	for _, f := range planner.Failed {
		if f == "git_validate" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected 'git_validate' in planner.Failed, got: %v", planner.Failed)
	}
}

func TestExecuteSetup_ModelOverridePrecedenceOverDefaultModel(t *testing.T) {
	tempDir := t.TempDir()
	atlasDir := filepath.Join(tempDir, ".atlas")
	_ = os.MkdirAll(atlasDir, 0755)
	_ = os.WriteFile(filepath.Join(atlasDir, "config.json"), []byte(`{
		"llm_provider": "anthropic",
		"default_model": "claude-sonnet-5"
	}`), 0644)

	t.Setenv("OPENAI_API_KEY", "test-openai-key")

	cfg, _, _, _, llmModel, _, _, err := executeSetup(context.Background(), tempDir, "", RunOptions{
		Action:        ActionBuild,
		JSONMode:      true,
		ModelOverride: "gpt-5.6-sol",
	})
	if err != nil {
		t.Fatalf("executeSetup failed: %v", err)
	}
	if cfg.DefaultModel != "" {
		t.Errorf("expected cfg.DefaultModel to be cleared on ModelOverride, got %q", cfg.DefaultModel)
	}
	if llmModel.ModelID() != "gpt-5.6-sol" {
		t.Errorf("expected resolved model gpt-5.6-sol, got %q", llmModel.ModelID())
	}
}

func TestRun_JSONMode_StdoutPurity(t *testing.T) {
	tempDir := t.TempDir()
	atlasDir := filepath.Join(tempDir, ".atlas")
	_ = os.MkdirAll(atlasDir, 0755)
	_ = os.WriteFile(filepath.Join(atlasDir, "config.json"), []byte(`{
		"llm_provider": "openai",
		"default_model": "gpt-5.6-sol"
	}`), 0644)
	_ = os.WriteFile(filepath.Join(tempDir, "package.json"), []byte(`{"name": "test-pkg", "scripts": {"build": "echo ok"}}`), 0644)
	_ = os.Mkdir(filepath.Join(tempDir, "node_modules"), 0755)

	t.Setenv("OPENAI_API_KEY", "test-openai-key")

	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w

	runErr := Run(context.Background(), tempDir, "", RunOptions{
		Action:       ActionBuild,
		JSONMode:     true,
		BuildCommand: "echo ok",
	})

	_ = w.Close()
	os.Stdout = origStdout

	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()

	if runErr != nil {
		t.Fatalf("Run failed: %v (stdout: %s)", runErr, buf.String())
	}

	out := strings.TrimSpace(buf.String())
	if strings.Contains(out, "Build succeeded") || strings.Contains(out, "Config") {
		t.Fatalf("expected pure JSON stdout without human text, got:\n%s", out)
	}

	var summary PipelineSummary
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("expected valid JSON stdout, got unmarshal error %v; raw output:\n%s", err, out)
	}
	if !summary.Success {
		t.Errorf("expected summary.Success=true, got false (error: %s)", summary.Error)
	}
}

func TestExecuteBuildLoop_DjangoPreconditionsErrorIncludesDetails(t *testing.T) {
	tempDir := t.TempDir()
	sessDir := t.TempDir()

	ws := &workspace.Workspace{Root: tempDir, Exists: true}
	sess := session.New(tempDir)
	planner := NewPlanner("deploy")
	llm := &mockLLMModel{}

	opts := RunOptions{JSONMode: true, Action: ActionDeploy}
	err := executeBuildLoop(context.Background(), ws, sess, sessDir, planner, llm, nil, "django", "pip", "render", opts)
	if err == nil {
		t.Fatal("expected error when django preconditions fail, got nil")
	}
	if !strings.Contains(err.Error(), "django preconditions failed:") {
		t.Errorf("expected error to contain 'django preconditions failed:', got: %v", err)
	}
	if strings.TrimSpace(strings.TrimPrefix(err.Error(), "django preconditions failed:")) == "" {
		t.Errorf("expected error to include precondition failure details, got: %v", err)
	}
}

func clearLLMTestEnv(t *testing.T) {
	t.Helper()
	keyring.MockInit()
	cfgDir := t.TempDir()
	t.Setenv("HOME", cfgDir)
	t.Setenv("APPDATA", cfgDir)
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	for _, k := range []string{
		"ANTHROPIC_API_KEY",
		"OPENAI_API_KEY",
		"GEMINI_API_KEY",
		"GOOGLE_API_KEY",
		"GROQ_API_KEY",
		"MISTRAL_API_KEY",
		"XAI_API_KEY",
		"OPENROUTER_API_KEY",
	} {
		t.Setenv(k, "")
	}
}

func TestRun_KeylessBuild_SucceedsWithoutModel(t *testing.T) {
	clearLLMTestEnv(t)
	tempDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(tempDir, "package.json"), []byte(`{"name": "test-pkg", "scripts": {"build": "echo ok"}}`), 0644)
	_ = os.Mkdir(filepath.Join(tempDir, "node_modules"), 0755)

	err := Run(context.Background(), tempDir, "", RunOptions{
		Action:        ActionBuild,
		JSONMode:      true,
		ModelOverride: "",
		BuildCommand:  "echo ok",
	})
	if err != nil {
		t.Fatalf("expected keyless build to succeed, got: %v", err)
	}
}

func TestRun_ModelNone_SucceedsWithoutModel(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-openai-key")
	tempDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(tempDir, "package.json"), []byte(`{"name": "test-pkg", "scripts": {"build": "echo ok"}}`), 0644)
	_ = os.Mkdir(filepath.Join(tempDir, "node_modules"), 0755)

	err := Run(context.Background(), tempDir, "", RunOptions{
		Action:        ActionBuild,
		JSONMode:      true,
		ModelOverride: "none",
		BuildCommand:  "echo ok",
	})
	if err != nil {
		t.Fatalf("expected --model none build to succeed, got: %v", err)
	}
}

func TestRun_KeylessBuildFailure_ReturnsActionableError(t *testing.T) {
	clearLLMTestEnv(t)
	tempDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(tempDir, "package.json"), []byte(`{"name": "test-pkg", "scripts": {"build": "exit 1"}}`), 0644)
	_ = os.Mkdir(filepath.Join(tempDir, "node_modules"), 0755)

	err := Run(context.Background(), tempDir, "", RunOptions{
		Action:        ActionBuild,
		JSONMode:      true,
		ModelOverride: "",
		BuildCommand:  "exit 1",
	})
	if err == nil {
		t.Fatal("expected error on failing keyless build, got nil")
	}
	if !strings.Contains(err.Error(), "no LLM model/API key is configured") {
		t.Errorf("expected actionable error containing 'no LLM model/API key is configured', got: %v", err)
	}
}

func TestRun_ExplicitModelMissingKey_FailsFast(t *testing.T) {
	clearLLMTestEnv(t)
	tempDir := t.TempDir()

	err := Run(context.Background(), tempDir, "", RunOptions{
		Action:        ActionBuild,
		JSONMode:      true,
		ModelOverride: "groq",
		BuildCommand:  "echo ok",
	})
	if err == nil {
		t.Fatal("expected explicit model with missing key to fail fast, got nil")
	}
	if !strings.Contains(err.Error(), "resolving LLM model") {
		t.Errorf("expected error resolving LLM model, got: %v", err)
	}
}

func TestExecuteSetup_RejectsAgentWithModelNone(t *testing.T) {
	tempDir := t.TempDir()

	_, _, _, _, _, _, _, err := executeSetup(context.Background(), tempDir, "", RunOptions{
		Action:        ActionBuild,
		JSONMode:      true,
		AgentOverride: "claude",
		ModelOverride: "none",
	})
	if err == nil {
		t.Fatal("expected error when combining --agent and --model none, got nil")
	}
	if !strings.Contains(err.Error(), "cannot combine --agent and --model") {
		t.Errorf("expected 'cannot combine --agent and --model', got: %v", err)
	}
}

func TestRevertBackups_RemovesCreatedFilesAndRejectsTraversal(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "repo")
	sessDir := filepath.Join(ws, ".atlas", "sessions", "s1")
	if err := os.MkdirAll(filepath.Join(sessDir, "backups"), 0o755); err != nil {
		t.Fatal(err)
	}

	outsideFile := filepath.Join(base, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}

	existingFile := filepath.Join(ws, "existing.txt")
	if err := os.WriteFile(existingFile, []byte("modified"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "backups", "existing.txt"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	createdFile := filepath.Join(ws, "created.txt")
	if err := os.WriteFile(createdFile, []byte("temp"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tools.RecordCreatedFile(sessDir, "created.txt"); err != nil {
		t.Fatal(err)
	}
	if err := tools.RecordCreatedFile(sessDir, "already_missing.txt"); err != nil {
		t.Fatal(err)
	}
	if err := tools.RecordCreatedFile(sessDir, "../outside.txt"); err != nil {
		t.Fatal(err)
	}

	err := revertBackups(ws, sessDir)
	if err == nil {
		t.Fatal("expected error for traversal entry in created_files.json, got nil")
	}

	if got, _ := os.ReadFile(existingFile); string(got) != "original" {
		t.Errorf("existing.txt = %q, want %q", string(got), "original")
	}
	if _, statErr := os.Stat(createdFile); !os.IsNotExist(statErr) {
		t.Errorf("expected created.txt to be removed, stat err = %v", statErr)
	}
	if got, _ := os.ReadFile(outsideFile); string(got) != "keep me" {
		t.Errorf("outside.txt was modified or deleted: %q", string(got))
	}

	remaining, loadErr := tools.LoadCreatedFiles(sessDir)
	if loadErr != nil {
		t.Fatalf("LoadCreatedFiles failed: %v", loadErr)
	}
	if len(remaining) != 1 || remaining[0] != "../outside.txt" {
		t.Errorf("expected only rejected traversal entry left in record, got %v", remaining)
	}
}

func TestRevertBackups_CleanCreatedFiles(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(ws, ".atlas", "sessions", "s2")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}

	createdFile := filepath.Join(ws, "new.txt")
	if err := os.WriteFile(createdFile, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tools.RecordCreatedFile(sessDir, "new.txt"); err != nil {
		t.Fatal(err)
	}
	if err := tools.RecordCreatedFile(sessDir, "missing.txt"); err != nil {
		t.Fatal(err)
	}

	if err := revertBackups(ws, sessDir); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, statErr := os.Stat(createdFile); !os.IsNotExist(statErr) {
		t.Errorf("expected new.txt removed, stat err = %v", statErr)
	}
	remaining, err := tools.LoadCreatedFiles(sessDir)
	if err != nil {
		t.Fatalf("LoadCreatedFiles failed: %v", err)
	}
	if len(remaining) != 0 {
		t.Errorf("expected created_files.json cleared, got %v", remaining)
	}
}

func TestResolveDeployEnvironment(t *testing.T) {
	cases := []struct {
		name       string
		override   string
		branch     string
		provider   string
		isHeadless bool
		isPR       bool
		wantEnv    string
		wantWarn   bool
		wantErr    string
	}{
		{name: "explicit preview on vercel", override: "preview", branch: "main", provider: "vercel", wantEnv: "preview"},
		{name: "explicit production on feature branch", override: "production", branch: "feat/foo", provider: "netlify", wantEnv: "production"},
		{name: "explicit uppercase normalized", override: "PREVIEW", branch: "main", provider: "railway", wantEnv: "preview"},
		{name: "invalid override", override: "staging", branch: "main", provider: "vercel", wantErr: "invalid environment"},
		{name: "explicit preview on render errors", override: "preview", branch: "feat/foo", provider: "render", wantErr: "render does not support ad-hoc preview deployments"},
		{name: "PR event on vercel auto preview", branch: "main", provider: "vercel", isPR: true, wantEnv: "preview"},
		{name: "PR event on render errors", branch: "feat/foo", provider: "render", isPR: true, wantErr: "render does not support ad-hoc preview deployments via API"},
		{name: "main branch auto prod", branch: "main", provider: "vercel", wantEnv: "production"},
		{name: "master branch auto prod", branch: "master", provider: "netlify", wantEnv: "production"},
		{name: "detached HEAD interactive defaults to prod with warning", branch: "HEAD", provider: "railway", wantEnv: "production", wantWarn: true},
		{name: "detached HEAD headless errors", branch: "HEAD", provider: "railway", isHeadless: true, wantErr: "cannot infer deployment environment for detached HEAD"},
		{name: "empty branch interactive defaults to prod with warning", branch: "", provider: "vercel", wantEnv: "production", wantWarn: true},
		{name: "empty branch headless errors", branch: "", provider: "vercel", isHeadless: true, wantErr: "cannot infer deployment environment for detached HEAD"},
		{name: "feature branch on vercel auto preview", branch: "feat/login", provider: "vercel", wantEnv: "preview"},
		{name: "feature branch on netlify auto preview", branch: "feat/login", provider: "netlify", wantEnv: "preview"},
		{name: "feature branch on railway auto preview", branch: "feat/login", provider: "railway", wantEnv: "preview"},
		{name: "feature branch on render errors without prod", branch: "feat/login", provider: "render", wantErr: "render does not support ad-hoc preview deployments"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, warn, err := resolveDeployEnvironment(tc.override, tc.branch, tc.provider, tc.isHeadless, tc.isPR)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if env != tc.wantEnv {
				t.Errorf("env = %q, want %q", env, tc.wantEnv)
			}
			if tc.wantWarn && warn == "" {
				t.Errorf("expected non-empty warning for %s", tc.name)
			}
			if !tc.wantWarn && warn != "" {
				t.Errorf("expected empty warning, got %q", warn)
			}
		})
	}
}

func TestExecuteBuildLoop_HeadlessDeployPatchedGuard(t *testing.T) {
	setup := func(t *testing.T) (string, string, *mockLLMModel, string) {
		t.Helper()
		tempDir := t.TempDir()
		sessDir := t.TempDir()

		_ = os.WriteFile(filepath.Join(tempDir, "app.txt"), []byte("broken\n"), 0644)
		_ = os.WriteFile(filepath.Join(tempDir, "check.go"), []byte(`package main
import ("os"; "strings")
func main() {
	b, _ := os.ReadFile("app.txt")
	if !strings.Contains(string(b), "fixed") {
		os.Exit(1)
	}
}
`), 0644)
		_ = state.SaveJSON(sessDir, "project.json", map[string]interface{}{"framework": "go"})

		llm := &mockLLMModel{
			fn: func(params provider.GenerateParams) (*provider.GenerateResult, error) {
				return &provider.GenerateResult{
					Text:         `{"file": "app.txt", "old_str": "broken", "new_str": "fixed", "reasoning": "fix build"}`,
					FinishReason: provider.FinishStop,
				}, nil
			},
		}
		return tempDir, sessDir, llm, "abc1234"
	}

	t.Run("blocks headless deploy when AI patch applied without flag", func(t *testing.T) {
		tempDir, sessDir, llm, sha := setup(t)
		ws := &workspace.Workspace{Root: tempDir, Exists: true}
		sess := session.New(tempDir)
		planner := NewPlanner("deploy")

		err := executeBuildLoop(context.Background(), ws, sess, sessDir, planner, llm, &sha, "react", "npm", "vercel", RunOptions{
			Action:         ActionDeploy,
			NonInteractive: true,
			JSONMode:       true,
			DeployPatched:  false,
			BuildCommand:   "go run check.go",
		})
		if err == nil {
			t.Fatal("expected error blocking headless deploy of uncommitted AI patch, got nil")
		}
		if !strings.Contains(err.Error(), "uncommitted AI fixes") || !strings.Contains(err.Error(), "--deploy-patched") {
			t.Errorf("unexpected error: %v", err)
		}
	})

	t.Run("allows headless deploy when DeployPatched is true", func(t *testing.T) {
		tempDir, sessDir, llm, sha := setup(t)
		ws := &workspace.Workspace{Root: tempDir, Exists: true}
		sess := session.New(tempDir)
		planner := NewPlanner("deploy")

		err := executeBuildLoop(context.Background(), ws, sess, sessDir, planner, llm, &sha, "react", "npm", "vercel", RunOptions{
			Action:         ActionDeploy,
			NonInteractive: true,
			JSONMode:       true,
			DeployPatched:  true,
			BuildCommand:   "go run check.go",
		})
		if err != nil {
			t.Fatalf("expected headless deploy with DeployPatched=true to succeed, got: %v", err)
		}
	})

	t.Run("rejects DeployPatched on render", func(t *testing.T) {
		tempDir, sessDir, llm, sha := setup(t)
		ws := &workspace.Workspace{Root: tempDir, Exists: true}
		sess := session.New(tempDir)
		planner := NewPlanner("deploy")

		err := executeBuildLoop(context.Background(), ws, sess, sessDir, planner, llm, &sha, "react", "npm", "render", RunOptions{
			Action:         ActionDeploy,
			NonInteractive: true,
			JSONMode:       true,
			DeployPatched:  true,
			BuildCommand:   "go run check.go",
		})
		if err == nil {
			t.Fatal("expected error rejecting --deploy-patched on render, got nil")
		}
		if !strings.Contains(err.Error(), "render") || !strings.Contains(err.Error(), "commit and push") {
			t.Errorf("unexpected error: %v", err)
		}
	})
}

func TestBuildCreatedFilesDiff(t *testing.T) {
	wsRoot := t.TempDir()
	createdPath := filepath.Join(wsRoot, "src", "missing.ts")
	if err := os.MkdirAll(filepath.Dir(createdPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(createdPath, []byte("export const x = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := buildCreatedFilesDiff(wsRoot, []string{"src/missing.ts", "../outside.txt", "src/absent.ts"})
	if !strings.Contains(got, "diff --git a/src/missing.ts b/src/missing.ts") {
		t.Errorf("expected diff header for created file, got:\n%s", got)
	}
	if !strings.Contains(got, "+export const x = 1;") {
		t.Errorf("expected added line content, got:\n%s", got)
	}
	if strings.Contains(got, "outside.txt") || strings.Contains(got, "absent.ts") {
		t.Errorf("unexpected path in diff output:\n%s", got)
	}
}

type fakeDeployProvider struct {
	name           string
	deployURL      string
	healthErr      error
	rollbackCalled bool
}

func (f *fakeDeployProvider) Name() string { return f.name }

func (f *fakeDeployProvider) Deploy(_ context.Context, _ deploy.DeployInput) (*deploy.Deployment, error) {
	return &deploy.Deployment{
		URL:         f.deployURL,
		Provider:    f.name,
		ProviderRef: "preview-ref",
	}, nil
}

func (f *fakeDeployProvider) HealthCheck(_ context.Context, _ *deploy.Deployment) error {
	return f.healthErr
}

func (f *fakeDeployProvider) Rollback(_ context.Context, _ *deploy.Deployment, _ deploy.DeployInput) error {
	f.rollbackCalled = true
	return nil
}

func TestExecuteDeploy_PreviewDoesNotOverwriteLastHealthyOrRollback(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	sessDir := filepath.Join(atlasDir, "sessions", "s-preview")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}

	existingProd := &deploy.Deployment{
		URL:         "https://prod.example.com",
		Provider:    "vercel",
		ProviderRef: "prod-ref",
	}
	if err := SaveLastHealthy(atlasDir, "vercel", existingProd); err != nil {
		t.Fatalf("SaveLastHealthy: %v", err)
	}

	// 1. Healthy preview deploy must NOT overwrite last_healthy.json
	ws := &workspace.Workspace{Root: wsRoot, Exists: true}
	dep := NewDeployment("vercel")
	dep.Environment = "preview"
	fp := &fakeDeployProvider{name: "vercel", deployURL: "https://preview.example.com"}
	err := executeDeploy(context.Background(), ws, sessDir, NewPlanner("deploy"), &config.Config{}, dep, fp, "vercel", RunOptions{
		NonInteractive: true,
		JSONMode:       true,
	})
	if err != nil {
		t.Fatalf("expected healthy preview deploy to succeed, got: %v", err)
	}
	gotHealthy, err := LoadLastHealthy(atlasDir, "vercel")
	if err != nil {
		t.Fatalf("LoadLastHealthy: %v", err)
	}
	if gotHealthy == nil || gotHealthy.URL != existingProd.URL {
		t.Fatalf("expected last_healthy.json to stay %q, got %+v", existingProd.URL, gotHealthy)
	}

	// 2. Unhealthy preview deploy must NOT rollback production
	depFail := NewDeployment("vercel")
	depFail.Environment = "preview"
	fpFail := &fakeDeployProvider{
		name:      "vercel",
		deployURL: "https://bad-preview.example.com",
		healthErr: fmt.Errorf("status 500"),
	}
	err = executeDeploy(context.Background(), ws, sessDir, NewPlanner("deploy"), &config.Config{}, depFail, fpFail, "vercel", RunOptions{
		NonInteractive: true,
		JSONMode:       true,
		AutoRollback:   true,
	})
	if err == nil || !strings.Contains(err.Error(), "preview deployment health check failed") {
		t.Fatalf("expected preview health check failure error, got: %v", err)
	}
	if fpFail.rollbackCalled {
		t.Error("expected preview failure NOT to trigger production rollback")
	}
}
