package llm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zendev-sh/goai/provider"
)

type fakeAgentRunner struct {
	stdout string
	stderr string
	err    error

	gotDir   string
	gotEnv   []string
	gotStdin string
	gotName  string
	gotArgs  []string
}

func (f *fakeAgentRunner) Run(_ context.Context, dir string, env []string, stdin string, name string, args ...string) (string, string, error) {
	f.gotDir = dir
	f.gotEnv = env
	f.gotStdin = stdin
	f.gotName = name
	f.gotArgs = args
	return f.stdout, f.stderr, f.err
}

func testGenerateParams() provider.GenerateParams {
	return provider.GenerateParams{
		System: "system instructions",
		Messages: []provider.Message{
			{
				Role: provider.RoleUser,
				Content: []provider.Part{
					{Type: provider.PartText, Text: "fix the build error"},
				},
			},
		},
	}
}

func TestIsCLIAgentName(t *testing.T) {
	for _, name := range []string{"claude", "CLAUDE", " codex ", "Agy"} {
		if !IsCLIAgentName(name) {
			t.Errorf("IsCLIAgentName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", "openai", "gemini", "unknown"} {
		if IsCLIAgentName(name) {
			t.Errorf("IsCLIAgentName(%q) = true, want false", name)
		}
	}
}

func TestCLIAgentModel_Claude(t *testing.T) {
	runner := &fakeAgentRunner{
		stdout: `{"result":"{\"file\":\"main.go\",\"old_str\":\"a\",\"new_str\":\"b\"}","usage":{"input_tokens":12,"output_tokens":8}}`,
	}
	m := &CLIAgentModel{
		AgentName:     "claude",
		WorkspaceRoot: "/repo",
		BinaryPath:    "/usr/bin/claude",
		Timeout:       30 * time.Second,
		Runner:        runner,
	}

	if got := m.ModelID(); got != "cli:claude" {
		t.Fatalf("ModelID() = %q, want %q", got, "cli:claude")
	}

	res, err := m.DoGenerate(context.Background(), testGenerateParams())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Text != `{"file":"main.go","old_str":"a","new_str":"b"}` {
		t.Errorf("Text = %q", res.Text)
	}
	if res.Usage.InputTokens != 12 || res.Usage.OutputTokens != 8 || res.Usage.TotalTokens != 20 {
		t.Errorf("Usage = %+v, want in=12 out=8 total=20", res.Usage)
	}
	if res.FinishReason != provider.FinishStop {
		t.Errorf("FinishReason = %q, want %q", res.FinishReason, provider.FinishStop)
	}

	foundEnv := false
	for _, e := range runner.gotEnv {
		if e == "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1" {
			foundEnv = true
			break
		}
	}
	if !foundEnv {
		t.Errorf("expected CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1 in env, got %v", runner.gotEnv)
	}
	if !strings.Contains(runner.gotStdin, "system instructions") || !strings.Contains(runner.gotStdin, "fix the build error") {
		t.Errorf("unexpected stdin: %q", runner.gotStdin)
	}
	wantArgs := []string{"-p", "--output-format", "json", "--permission-mode", "plan", "--strict-mcp-config", "--tools", ""}
	if strings.Join(runner.gotArgs, " ") != strings.Join(wantArgs, " ") {
		t.Errorf("args = %v, want %v", runner.gotArgs, wantArgs)
	}
}

func TestCLIAgentModel_ClaudeFallbackRawStdout(t *testing.T) {
	runner := &fakeAgentRunner{
		stdout: "  plain text response  \n",
	}
	m := &CLIAgentModel{
		AgentName: "claude",
		Runner:    runner,
	}
	res, err := m.DoGenerate(context.Background(), testGenerateParams())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Text != "plain text response" {
		t.Errorf("Text = %q, want %q", res.Text, "plain text response")
	}
}

func TestCLIAgentModel_Codex(t *testing.T) {
	runner := &fakeAgentRunner{
		stdout: strings.Join([]string{
			`{"type":"item.completed","item":{"type":"agent_message","text":"first draft"}}`,
			`{"type":"item.completed","item":{"type":"tool_call","text":"ignored"}}`,
			`{"type":"item.completed","item":{"type":"agent_message","text":"final answer"}}`,
			`{"type":"turn.completed","usage":{"input_tokens":50,"output_tokens":10}}`,
		}, "\n"),
	}
	m := &CLIAgentModel{
		AgentName:     "codex",
		WorkspaceRoot: "/repo",
		BinaryPath:    "/usr/bin/codex",
		Runner:        runner,
	}

	res, err := m.DoGenerate(context.Background(), testGenerateParams())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Text != "final answer" {
		t.Errorf("Text = %q, want %q", res.Text, "final answer")
	}
	if res.Usage.InputTokens != 50 || res.Usage.OutputTokens != 10 || res.Usage.TotalTokens != 60 {
		t.Errorf("Usage = %+v, want in=50 out=10 total=60", res.Usage)
	}
	wantArgs := []string{"exec", "--json", "--ignore-user-config", "--cd", "/repo", "--skip-git-repo-check", "-s", "read-only", "-c", "approval_policy=never", "-"}
	if strings.Join(runner.gotArgs, " ") != strings.Join(wantArgs, " ") {
		t.Errorf("args = %v, want %v", runner.gotArgs, wantArgs)
	}
}

func TestCLIAgentModel_AgyStreamAndFallback(t *testing.T) {
	t.Run("streams text_delta", func(t *testing.T) {
		runner := &fakeAgentRunner{
			stdout: strings.Join([]string{
				`{"step_update":{"step_type":"agent_response","text_delta":"hello "}}`,
				`{"step_update":{"step_type":"thinking","text_delta":"ignore"}}`,
				`{"step_update":{"step_type":"agent_response","text_delta":"world"}}`,
				`{"result":{"status":"SUCCESS","response":"fallback","usage":{"input_tokens":7,"output_tokens":3}}}`,
			}, "\n"),
		}
		m := &CLIAgentModel{
			AgentName: "agy",
			Timeout:   45 * time.Second,
			Runner:    runner,
		}

		res, err := m.DoGenerate(context.Background(), testGenerateParams())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Text != "hello world" {
			t.Errorf("Text = %q, want %q", res.Text, "hello world")
		}
		if res.Usage.InputTokens != 7 || res.Usage.OutputTokens != 3 || res.Usage.TotalTokens != 10 {
			t.Errorf("Usage = %+v, want in=7 out=3 total=10", res.Usage)
		}

		if !strings.HasSuffix(runner.gotStdin, "\n") {
			t.Fatalf("expected agy stdin to end with newline, got %q", runner.gotStdin)
		}
		var payload struct {
			Event   string `json:"event"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(runner.gotStdin)), &payload); err != nil {
			t.Fatalf("expected valid NDJSON stdin for agy: %v", err)
		}
		if payload.Event != "user" || !strings.Contains(payload.Message.Content, "fix the build error") {
			t.Errorf("unexpected agy stdin payload: %+v", payload)
		}

		wantArgs := []string{"--output-format", "stream-json", "--mode", "plan", "--disable-slash-commands", "--print-timeout", "45s", "--input-format", "stream-json"}
		if strings.Join(runner.gotArgs, " ") != strings.Join(wantArgs, " ") {
			t.Errorf("args = %v, want %v", runner.gotArgs, wantArgs)
		}
	})

	t.Run("falls back to result.response", func(t *testing.T) {
		runner := &fakeAgentRunner{
			stdout: `{"result":{"status":"SUCCESS","response":"only result response"}}`,
		}
		m := &CLIAgentModel{AgentName: "agy", Runner: runner}
		res, err := m.DoGenerate(context.Background(), testGenerateParams())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Text != "only result response" {
			t.Errorf("Text = %q, want %q", res.Text, "only result response")
		}
	})

	t.Run("non-SUCCESS status fails even on exit code 0", func(t *testing.T) {
		runner := &fakeAgentRunner{
			stdout: `{"result":{"status":"ERROR","response":"boom"}}`,
			err:    nil,
		}
		m := &CLIAgentModel{AgentName: "agy", Runner: runner}
		_, err := m.DoGenerate(context.Background(), testGenerateParams())
		if err == nil {
			t.Fatal("expected error for non-SUCCESS agy status, got nil")
		}
		if !strings.Contains(err.Error(), "ERROR") {
			t.Errorf("expected error mentioning status ERROR, got %v", err)
		}
	})

	t.Run("missing result status fails even with text deltas", func(t *testing.T) {
		runner := &fakeAgentRunner{
			stdout: `{"step_update":{"step_type":"agent_response","text_delta":"partial"}}`,
			err:    nil,
		}
		m := &CLIAgentModel{AgentName: "agy", Runner: runner}
		_, err := m.DoGenerate(context.Background(), testGenerateParams())
		if err == nil {
			t.Fatal("expected error for missing agy result status, got nil")
		}
		if !strings.Contains(err.Error(), "non-SUCCESS") {
			t.Errorf("expected error mentioning non-SUCCESS status, got %v", err)
		}
	})
}

func TestCLIAgentModel_StderrTailCappedAt64KB(t *testing.T) {
	prefix := strings.Repeat("A", 1024)
	body := strings.Repeat("B", maxStderrBytes-10)
	tail := "TAIL_ERROR"
	hugeStderr := prefix + body + tail

	runner := &fakeAgentRunner{
		stderr: hugeStderr,
		err:    errors.New("exit status 1"),
	}
	m := &CLIAgentModel{
		AgentName: "claude",
		Runner:    runner,
	}

	_, err := m.DoGenerate(context.Background(), testGenerateParams())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	errMsg := err.Error()
	if !strings.HasSuffix(errMsg, tail) {
		t.Errorf("expected error to end with %q", tail)
	}
	if strings.Contains(errMsg, prefix) {
		t.Errorf("expected leading bytes to be trimmed by 64KB cap")
	}

	// Also verify tailBuffer directly.
	tb := &tailBuffer{limit: maxStderrBytes}
	_, _ = tb.Write([]byte(hugeStderr))
	if len(tb.String()) != maxStderrBytes {
		t.Errorf("tailBuffer length = %d, want %d", len(tb.String()), maxStderrBytes)
	}
	if !strings.HasSuffix(tb.String(), tail) {
		t.Errorf("tailBuffer did not retain tail %q", tail)
	}
}

func TestCLIAgentModel_DoStreamUnsupported(t *testing.T) {
	m := &CLIAgentModel{AgentName: "claude"}
	if _, err := m.DoStream(context.Background(), testGenerateParams()); err == nil {
		t.Fatal("expected error from DoStream, got nil")
	}
}

type seqAgentRunner struct {
	responses []struct {
		stdout string
		stderr string
		err    error
	}
	calls [][]string
}

func (s *seqAgentRunner) Run(_ context.Context, _ string, _ []string, _ string, _ string, args ...string) (string, string, error) {
	s.calls = append(s.calls, append([]string(nil), args...))
	idx := len(s.calls) - 1
	if idx >= len(s.responses) {
		return "", "", errors.New("unexpected extra call")
	}
	r := s.responses[idx]
	return r.stdout, r.stderr, r.err
}

func TestCLIAgentModel_ClaudeSessionResume(t *testing.T) {
	runner := &seqAgentRunner{
		responses: []struct {
			stdout string
			stderr string
			err    error
		}{
			{stdout: `{"result":"turn1","session_id":"sess-claude-1","usage":{"input_tokens":100,"output_tokens":20}}`},
			{stdout: `{"result":"turn2","session_id":"sess-claude-1","usage":{"input_tokens":30,"output_tokens":10}}`},
		},
	}
	m := &CLIAgentModel{
		AgentName:     "claude",
		WorkspaceRoot: "/repo",
		BinaryPath:    "/usr/bin/claude",
		Runner:        runner,
	}

	if m.HasSession() {
		t.Fatal("expected HasSession() == false before turn 1")
	}

	res1, err := m.DoGenerate(context.Background(), testGenerateParams())
	if err != nil {
		t.Fatalf("turn 1 error: %v", err)
	}
	if !m.HasSession() {
		t.Fatal("expected HasSession() == true after turn 1")
	}
	if res1.Usage.InputTokens != 100 || res1.Usage.OutputTokens != 20 || res1.Usage.TotalTokens != 120 {
		t.Errorf("turn 1 Usage = %+v, want in=100 out=20 total=120", res1.Usage)
	}
	wantArgs1 := []string{"-p", "--output-format", "json", "--permission-mode", "plan", "--strict-mcp-config", "--tools", ""}
	if strings.Join(runner.calls[0], " ") != strings.Join(wantArgs1, " ") {
		t.Errorf("turn 1 args = %v, want %v", runner.calls[0], wantArgs1)
	}

	res2, err := m.DoGenerate(context.Background(), testGenerateParams())
	if err != nil {
		t.Fatalf("turn 2 error: %v", err)
	}
	if res2.Usage.InputTokens != 30 || res2.Usage.OutputTokens != 10 || res2.Usage.TotalTokens != 40 {
		t.Errorf("turn 2 Usage = %+v, want per-turn in=30 out=10 total=40", res2.Usage)
	}
	wantArgs2 := append(append([]string(nil), wantArgs1...), "--resume", "sess-claude-1")
	if strings.Join(runner.calls[1], " ") != strings.Join(wantArgs2, " ") {
		t.Errorf("turn 2 args = %v, want %v", runner.calls[1], wantArgs2)
	}
}

func TestCLIAgentModel_CodexSessionResumeAndDeltaUsage(t *testing.T) {
	runner := &seqAgentRunner{
		responses: []struct {
			stdout string
			stderr string
			err    error
		}{
			{stdout: strings.Join([]string{
				`{"type":"thread.started","thread_id":"thread-codex-1"}`,
				`{"type":"item.completed","item":{"type":"agent_message","text":"turn1"}}`,
				`{"type":"turn.completed","usage":{"input_tokens":100,"output_tokens":20}}`,
			}, "\n")},
			{stdout: strings.Join([]string{
				`{"type":"item.completed","item":{"type":"agent_message","text":"turn2"}}`,
				`{"type":"turn.completed","usage":{"input_tokens":150,"output_tokens":35}}`,
			}, "\n")},
		},
	}
	m := &CLIAgentModel{
		AgentName:     "codex",
		WorkspaceRoot: "/repo",
		BinaryPath:    "/usr/bin/codex",
		Runner:        runner,
	}

	res1, err := m.DoGenerate(context.Background(), testGenerateParams())
	if err != nil {
		t.Fatalf("turn 1 error: %v", err)
	}
	if !m.HasSession() {
		t.Fatal("expected HasSession() == true after turn 1")
	}
	if res1.Usage.InputTokens != 100 || res1.Usage.OutputTokens != 20 || res1.Usage.TotalTokens != 120 {
		t.Errorf("turn 1 Usage = %+v, want in=100 out=20 total=120", res1.Usage)
	}

	res2, err := m.DoGenerate(context.Background(), testGenerateParams())
	if err != nil {
		t.Fatalf("turn 2 error: %v", err)
	}
	if res2.Usage.InputTokens != 50 || res2.Usage.OutputTokens != 15 || res2.Usage.TotalTokens != 65 {
		t.Errorf("turn 2 Usage = %+v, want delta in=50 out=15 total=65", res2.Usage)
	}
	wantArgs2 := []string{"exec", "resume", "--json", "--ignore-user-config", "--skip-git-repo-check", "-c", "sandbox_mode=read-only", "-c", "approval_policy=never", "thread-codex-1", "-"}
	if strings.Join(runner.calls[1], " ") != strings.Join(wantArgs2, " ") {
		t.Errorf("turn 2 args = %v, want %v", runner.calls[1], wantArgs2)
	}
}

func TestCLIAgentModel_AgySessionResumeAndDeltaUsage(t *testing.T) {
	runner := &seqAgentRunner{
		responses: []struct {
			stdout string
			stderr string
			err    error
		}{
			{stdout: strings.Join([]string{
				`{"type":"init","conversation_id":"conv-agy-1"}`,
				`{"result":{"status":"SUCCESS","response":"turn1","usage":{"input_tokens":80,"output_tokens":10}}}`,
			}, "\n")},
			{stdout: `{"result":{"status":"SUCCESS","response":"turn2","conversation_id":"conv-agy-1","usage":{"input_tokens":120,"output_tokens":25}}}`},
		},
	}
	m := &CLIAgentModel{
		AgentName: "agy",
		Timeout:   30 * time.Second,
		Runner:    runner,
	}

	res1, err := m.DoGenerate(context.Background(), testGenerateParams())
	if err != nil {
		t.Fatalf("turn 1 error: %v", err)
	}
	if !m.HasSession() {
		t.Fatal("expected HasSession() == true after turn 1")
	}
	if res1.Usage.InputTokens != 80 || res1.Usage.OutputTokens != 10 || res1.Usage.TotalTokens != 90 {
		t.Errorf("turn 1 Usage = %+v, want in=80 out=10 total=90", res1.Usage)
	}

	res2, err := m.DoGenerate(context.Background(), testGenerateParams())
	if err != nil {
		t.Fatalf("turn 2 error: %v", err)
	}
	if res2.Usage.InputTokens != 40 || res2.Usage.OutputTokens != 15 || res2.Usage.TotalTokens != 55 {
		t.Errorf("turn 2 Usage = %+v, want delta in=40 out=15 total=55", res2.Usage)
	}
	wantArgs2 := []string{"--output-format", "stream-json", "--mode", "plan", "--disable-slash-commands", "--print-timeout", "30s", "--input-format", "stream-json", "--conversation", "conv-agy-1"}
	if strings.Join(runner.calls[1], " ") != strings.Join(wantArgs2, " ") {
		t.Errorf("turn 2 args = %v, want %v", runner.calls[1], wantArgs2)
	}
}

func TestCLIAgentModel_ResumeFailureResetsSession(t *testing.T) {
	t.Run("codex run error clears session and prevUsage", func(t *testing.T) {
		runner := &seqAgentRunner{
			responses: []struct {
				stdout string
				stderr string
				err    error
			}{
				{stdout: strings.Join([]string{
					`{"type":"thread.started","thread_id":"thread-1"}`,
					`{"type":"item.completed","item":{"type":"agent_message","text":"turn1"}}`,
					`{"type":"turn.completed","usage":{"input_tokens":100,"output_tokens":20}}`,
				}, "\n")},
				{stderr: "session not found", err: errors.New("exit status 1")},
				{stdout: strings.Join([]string{
					`{"type":"thread.started","thread_id":"thread-2"}`,
					`{"type":"item.completed","item":{"type":"agent_message","text":"fresh"}}`,
					`{"type":"turn.completed","usage":{"input_tokens":40,"output_tokens":5}}`,
				}, "\n")},
			},
		}
		m := &CLIAgentModel{
			AgentName:     "codex",
			WorkspaceRoot: "/repo",
			Runner:        runner,
		}

		if _, err := m.DoGenerate(context.Background(), testGenerateParams()); err != nil {
			t.Fatalf("turn 1 error: %v", err)
		}
		if !m.HasSession() {
			t.Fatal("expected HasSession() == true after turn 1")
		}
		if _, err := m.DoGenerate(context.Background(), testGenerateParams()); err == nil {
			t.Fatal("expected error on failed resume")
		}
		if m.HasSession() {
			t.Fatal("expected HasSession() == false after failed resume")
		}

		res3, err := m.DoGenerate(context.Background(), testGenerateParams())
		if err != nil {
			t.Fatalf("turn 3 error: %v", err)
		}
		if runner.calls[2][0] != "exec" || runner.calls[2][1] != "--json" {
			t.Errorf("expected turn 3 to start fresh exec session, got args %v", runner.calls[2])
		}
		if res3.Usage.InputTokens != 40 || res3.Usage.OutputTokens != 5 || res3.Usage.TotalTokens != 45 {
			t.Errorf("turn 3 Usage = %+v, want un-subtracted in=40 out=5 total=45", res3.Usage)
		}
	})

	t.Run("agy parse error on resume clears session", func(t *testing.T) {
		runner := &seqAgentRunner{
			responses: []struct {
				stdout string
				stderr string
				err    error
			}{
				{stdout: `{"type":"init","conversation_id":"conv-1"}` + "\n" + `{"result":{"status":"SUCCESS","response":"ok","usage":{"input_tokens":50,"output_tokens":10}}}`},
				{stdout: `{"result":{"status":"ERROR","response":"expired"}}`},
			},
		}
		m := &CLIAgentModel{
			AgentName: "agy",
			Timeout:   30 * time.Second,
			Runner:    runner,
		}

		if _, err := m.DoGenerate(context.Background(), testGenerateParams()); err != nil {
			t.Fatalf("turn 1 error: %v", err)
		}
		if !m.HasSession() {
			t.Fatal("expected HasSession() == true after turn 1")
		}
		if _, err := m.DoGenerate(context.Background(), testGenerateParams()); err == nil {
			t.Fatal("expected error on non-SUCCESS resume")
		}
		if m.HasSession() {
			t.Fatal("expected HasSession() == false after failed resume")
		}
	})

	t.Run("claude run error on resume clears session", func(t *testing.T) {
		runner := &seqAgentRunner{
			responses: []struct {
				stdout string
				stderr string
				err    error
			}{
				{stdout: `{"result":"ok","session_id":"sess-1","usage":{"input_tokens":10,"output_tokens":5}}`},
				{stderr: "boom", err: errors.New("exit status 1")},
			},
		}
		m := &CLIAgentModel{
			AgentName: "claude",
			Runner:    runner,
		}

		if _, err := m.DoGenerate(context.Background(), testGenerateParams()); err != nil {
			t.Fatalf("turn 1 error: %v", err)
		}
		if _, err := m.DoGenerate(context.Background(), testGenerateParams()); err == nil {
			t.Fatal("expected error on failed resume")
		}
		if m.HasSession() {
			t.Fatal("expected HasSession() == false after failed resume")
		}
	})
}

func TestBuildCmdShimCommandLine(t *testing.T) {
	got := buildCmdShimCommandLine(`C:\Users\Jane Doe\npm\codex.cmd`, []string{"exec", `C:\work tree`, ""})
	want := `cmd.exe /d /c ""C:\Users\Jane Doe\npm\codex.cmd" exec "C:\work tree" """`
	if got != want {
		t.Fatalf("buildCmdShimCommandLine() =\n  %s\nwant:\n  %s", got, want)
	}
}

func TestExecAgentCommandRunner_WindowsCmdShim(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific batch shim test")
	}

	t.Run("rejects metacharacter in shim name", func(t *testing.T) {
		_, _, err := (execAgentCommandRunner{}).Run(
			context.Background(),
			t.TempDir(),
			nil,
			"",
			`C:\R&D\codex.cmd`,
			"exec",
		)
		if err == nil {
			t.Fatal("expected error for shim path containing &, got nil")
		}
		if !strings.Contains(err.Error(), "unsafe") {
			t.Fatalf("expected unsafe path error, got: %v", err)
		}
	})

	t.Run("runs shim with spaces in shim path, workspace dir, and args", func(t *testing.T) {
		base := t.TempDir()
		shimDir := filepath.Join(base, "shim dir with spaces")
		workDir := filepath.Join(base, "work dir with spaces")
		if err := os.MkdirAll(shimDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		shimPath := filepath.Join(shimDir, "echo shim.cmd")
		if err := os.WriteFile(shimPath, []byte("@echo off\r\necho ok %*\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		stdout, stderr, err := (execAgentCommandRunner{}).Run(
			context.Background(),
			workDir,
			nil,
			"",
			shimPath,
			"--cd",
			workDir,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v (stderr: %s)", err, stderr)
		}
		if !strings.Contains(stdout, "ok --cd") || !strings.Contains(stdout, workDir) {
			t.Fatalf("unexpected stdout: %q", stdout)
		}
	})
}

func TestConfigureCmdProcess_SetsCancel(t *testing.T) {
	cmd := exec.Command("example")
	configureCmdProcess(cmd)

	if cmd.Cancel == nil {
		t.Fatal("expected cmd.Cancel to be configured")
	}
	if err := cmd.Cancel(); err != nil {
		t.Fatalf("expected cmd.Cancel() to return nil when Process is nil, got: %v", err)
	}
}

func TestExecAgentCommandRunner_CancelStopsProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	var name string
	var args []string
	if runtime.GOOS == "windows" {
		name = "cmd.exe"
		args = []string{"/d", "/c", "ping -n 30 127.0.0.1 >nul"}
	} else {
		name = "sh"
		args = []string{"-c", "sleep 30 & wait"}
	}

	start := time.Now()
	_, _, err := (execAgentCommandRunner{}).Run(ctx, t.TempDir(), nil, "", name, args...)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected cancellation error, got nil")
	}
	if elapsed > 10*time.Second {
		t.Fatalf("expected cancelled command to stop promptly, took %v", elapsed)
	}
}

func TestAgentNameFromBinary(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "claude", want: "claude"},
		{in: "/usr/local/bin/claude", want: "claude"},
		{in: `codex.cmd`, want: "codex"},
		{in: `AGY.EXE`, want: "agy"},
		{in: "my shim.cmd", want: "my shim"},
	}
	for _, tc := range cases {
		if got := agentNameFromBinary(tc.in); got != tc.want {
			t.Errorf("agentNameFromBinary(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBuildScopedAgentEnv(t *testing.T) {
	envToMap := func(env []string) map[string]string {
		m := make(map[string]string, len(env))
		for _, entry := range env {
			k, v, ok := strings.Cut(entry, "=")
			if ok {
				m[k] = v
			}
		}
		return m
	}

	baseEnv := []string{
		"PATH=/usr/bin",
		"HOME=/home/dev",
		"DATABASE_URL=postgres://secret",
		"VERCEL_TOKEN=v_secret",
		"GROQ_API_KEY=g_secret",
		"ANTHROPIC_API_KEY=anth_key",
		"CLAUDE_CONFIG_DIR=/home/dev/.claude",
		"OPENAI_API_KEY=oai_key",
		"CODEX_HOME=/home/dev/.codex",
		"GEMINI_API_KEY=gem_key",
		"ANTIGRAVITY_FOO=bar",
		"path=/old/path",
	}
	extra := []string{
		"PATH=/override/bin",
		"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1",
	}

	t.Run("claude", func(t *testing.T) {
		got := envToMap(buildScopedAgentEnv("claude", baseEnv, extra))
		if got["PATH"] != "/override/bin" {
			t.Errorf("expected extra PATH override, got %q", got["PATH"])
		}
		if _, dup := got["path"]; dup {
			t.Errorf("expected case-insensitive duplicate path to be overridden, got map %v", got)
		}
		if got["HOME"] != "/home/dev" {
			t.Errorf("expected HOME preserved, got %q", got["HOME"])
		}
		if got["ANTHROPIC_API_KEY"] != "anth_key" || got["CLAUDE_CONFIG_DIR"] != "/home/dev/.claude" {
			t.Errorf("expected claude env vars preserved, got %v", got)
		}
		if got["CLAUDE_CODE_DISABLE_BACKGROUND_TASKS"] != "1" {
			t.Errorf("expected extra env var set, got %v", got)
		}
		for _, forbidden := range []string{"DATABASE_URL", "VERCEL_TOKEN", "GROQ_API_KEY", "OPENAI_API_KEY", "CODEX_HOME", "GEMINI_API_KEY", "ANTIGRAVITY_FOO"} {
			if _, ok := got[forbidden]; ok {
				t.Errorf("expected %s to be stripped for claude, got %v", forbidden, got)
			}
		}
	})

	t.Run("codex", func(t *testing.T) {
		got := envToMap(buildScopedAgentEnv("codex", baseEnv, nil))
		if got["path"] != "/old/path" || got["HOME"] != "/home/dev" {
			t.Errorf("expected PATH/HOME preserved (case-insensitive dedup), got %v", got)
		}
		if _, dup := got["PATH"]; dup {
			t.Errorf("expected case-insensitive duplicate PATH to be deduplicated, got %v", got)
		}
		if got["OPENAI_API_KEY"] != "oai_key" || got["CODEX_HOME"] != "/home/dev/.codex" {
			t.Errorf("expected codex env vars preserved, got %v", got)
		}
		for _, forbidden := range []string{"DATABASE_URL", "VERCEL_TOKEN", "GROQ_API_KEY", "ANTHROPIC_API_KEY", "CLAUDE_CONFIG_DIR", "GEMINI_API_KEY", "ANTIGRAVITY_FOO"} {
			if _, ok := got[forbidden]; ok {
				t.Errorf("expected %s to be stripped for codex, got %v", forbidden, got)
			}
		}
	})

	t.Run("agy", func(t *testing.T) {
		got := envToMap(buildScopedAgentEnv("agy", baseEnv, nil))
		if got["HOME"] != "/home/dev" {
			t.Errorf("expected HOME preserved, got %v", got)
		}
		if got["GEMINI_API_KEY"] != "gem_key" || got["ANTIGRAVITY_FOO"] != "bar" {
			t.Errorf("expected agy env vars preserved, got %v", got)
		}
		for _, forbidden := range []string{"DATABASE_URL", "VERCEL_TOKEN", "GROQ_API_KEY", "ANTHROPIC_API_KEY", "CLAUDE_CONFIG_DIR", "OPENAI_API_KEY", "CODEX_HOME"} {
			if _, ok := got[forbidden]; ok {
				t.Errorf("expected %s to be stripped for agy, got %v", forbidden, got)
			}
		}
	})
}
