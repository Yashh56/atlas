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

	"github.com/Yashh56/atlas/internal/session"
	"github.com/Yashh56/atlas/internal/state"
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
