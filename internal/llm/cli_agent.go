package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/zendev-sh/goai/provider"
)

const (
	maxStderrBytes         = 64 * 1024
	defaultCLIAgentTimeout = 120 * time.Second
)

// AgentCommandRunner executes an external CLI agent command.
type AgentCommandRunner interface {
	Run(ctx context.Context, dir string, env []string, stdin string, name string, args ...string) (stdout string, stderr string, err error)
}

type execAgentCommandRunner struct{}

func (execAgentCommandRunner) Run(ctx context.Context, dir string, env []string, stdin string, name string, args ...string) (string, string, error) {
	cmdName := name
	cmdArgs := args
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(name))
		if ext == ".cmd" || ext == ".bat" {
			if strings.ContainsAny(dir, "&|<>^%!\"") {
				return "", "", fmt.Errorf("workspace path %q contains characters unsafe for Windows batch shim %s", dir, name)
			}
			for _, a := range args {
				if strings.ContainsAny(a, "&|<>^%!\"") {
					return "", "", fmt.Errorf("argument %q contains characters unsafe for Windows batch shim %s", a, name)
				}
			}
			cmdArgs = append([]string{"/d", "/c", name}, args...)
			cmdName = "cmd.exe"
		}
	}

	cmd := exec.CommandContext(ctx, cmdName, cmdArgs...)
	cmd.Dir = dir
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = strings.NewReader(stdin)

	var stdout bytes.Buffer
	stderr := &tailBuffer{limit: maxStderrBytes}
	cmd.Stdout = &stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

type tailBuffer struct {
	limit int
	buf   []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.limit <= 0 {
		return n, nil
	}
	if len(p) >= b.limit {
		b.buf = append(b.buf[:0], p[len(p)-b.limit:]...)
		return n, nil
	}
	overflow := len(b.buf) + len(p) - b.limit
	if overflow > 0 {
		b.buf = append(b.buf[:0], b.buf[overflow:]...)
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

func (b *tailBuffer) String() string {
	return string(b.buf)
}

func capStderr(s string) string {
	if len(s) > maxStderrBytes {
		return s[len(s)-maxStderrBytes:]
	}
	return s
}

// IsCLIAgentName reports whether name refers to a supported external coding-agent CLI.
func IsCLIAgentName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "claude", "codex", "agy":
		return true
	default:
		return false
	}
}

// CLIAgentModel adapts an external coding-agent CLI to provider.LanguageModel.
type CLIAgentModel struct {
	AgentName     string
	WorkspaceRoot string
	BinaryPath    string
	Timeout       time.Duration
	Runner        AgentCommandRunner
}

// ModelID returns "cli:<agent>".
func (m *CLIAgentModel) ModelID() string {
	return "cli:" + strings.ToLower(strings.TrimSpace(m.AgentName))
}

// DoStream is not supported for CLI agent models.
func (m *CLIAgentModel) DoStream(_ context.Context, _ provider.GenerateParams) (*provider.StreamResult, error) {
	return nil, fmt.Errorf("streaming is not supported for CLI agent models")
}

// DoGenerate invokes the configured CLI agent and parses its structured output.
func (m *CLIAgentModel) DoGenerate(ctx context.Context, params provider.GenerateParams) (*provider.GenerateResult, error) {
	agent := strings.ToLower(strings.TrimSpace(m.AgentName))
	if !IsCLIAgentName(agent) {
		return nil, fmt.Errorf("unsupported CLI agent %q", m.AgentName)
	}

	timeout := m.Timeout
	if timeout <= 0 {
		timeout = defaultCLIAgentTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	runner := m.Runner
	if runner == nil {
		runner = execAgentCommandRunner{}
	}

	binary := m.BinaryPath
	if binary == "" {
		binary = agent
	}

	prompt := buildCombinedPrompt(params)

	var (
		text  string
		usage provider.Usage
		err   error
	)

	switch agent {
	case "claude":
		args := []string{
			"-p",
			"--output-format", "json",
			"--permission-mode", "plan",
			"--no-session-persistence",
			"--strict-mcp-config",
			"--restricted",
			"--tools", "",
		}
		env := []string{"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1"}
		stdout, stderr, runErr := runner.Run(runCtx, m.WorkspaceRoot, env, prompt, binary, args...)
		if runErr != nil {
			return nil, formatRunnerError(agent, runErr, stderr)
		}
		text, usage = parseClaudeOutput(stdout)

	case "codex":
		args := []string{
			"exec",
			"--json",
			"--ignore-user-config",
			"--cd", m.WorkspaceRoot,
			"--skip-git-repo-check",
			"-s", "read-only",
			"-c", "approval_policy=never",
			"-",
		}
		stdout, stderr, runErr := runner.Run(runCtx, m.WorkspaceRoot, nil, prompt, binary, args...)
		if runErr != nil {
			return nil, formatRunnerError(agent, runErr, stderr)
		}
		text, usage = parseCodexOutput(stdout)

	case "agy":
		timeoutSec := int(math.Ceil(timeout.Seconds()))
		if timeoutSec <= 0 {
			timeoutSec = int(defaultCLIAgentTimeout.Seconds())
		}
		args := []string{
			"--output-format", "stream-json",
			"--mode", "plan",
			"--disable-slash-commands",
			"--print-timeout", fmt.Sprintf("%ds", timeoutSec),
			"--input-format", "stream-json",
		}
		payload := struct {
			Event   string `json:"event"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}{
			Event: "user",
		}
		payload.Message.Content = prompt
		stdinBytes, marshalErr := json.Marshal(payload)
		if marshalErr != nil {
			return nil, fmt.Errorf("cli agent %s: marshaling stdin: %w", agent, marshalErr)
		}
		stdout, stderr, runErr := runner.Run(runCtx, m.WorkspaceRoot, nil, string(stdinBytes)+"\n", binary, args...)
		if runErr != nil {
			return nil, formatRunnerError(agent, runErr, stderr)
		}
		text, usage, err = parseAgyOutput(stdout)
		if err != nil {
			return nil, err
		}
	}

	if usage.TotalTokens == 0 && (usage.InputTokens > 0 || usage.OutputTokens > 0) {
		usage.TotalTokens = usage.InputTokens + usage.OutputTokens
	}

	return &provider.GenerateResult{
		Text:         text,
		FinishReason: provider.FinishStop,
		Usage:        usage,
	}, nil
}

// ResolveCLIAgent validates agentName, locates its binary on PATH, and returns a CLIAgentModel.
func ResolveCLIAgent(agentName, workspaceRoot string) (Model, error) {
	name := strings.ToLower(strings.TrimSpace(agentName))
	if !IsCLIAgentName(name) {
		return nil, fmt.Errorf("unsupported CLI agent %q (supported: claude, codex, agy)", agentName)
	}
	binPath, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("CLI agent %q not found on PATH: %w", name, err)
	}
	return &CLIAgentModel{
		AgentName:     name,
		WorkspaceRoot: workspaceRoot,
		BinaryPath:    binPath,
		Timeout:       defaultCLIAgentTimeout,
		Runner:        execAgentCommandRunner{},
	}, nil
}

func buildCombinedPrompt(params provider.GenerateParams) string {
	var parts []string
	if s := strings.TrimSpace(params.System); s != "" {
		parts = append(parts, s)
	}
	for _, msg := range params.Messages {
		for _, p := range msg.Content {
			if p.Type == provider.PartText && p.Text != "" {
				parts = append(parts, p.Text)
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

func formatRunnerError(agent string, err error, stderr string) error {
	tail := strings.TrimSpace(capStderr(stderr))
	if tail != "" {
		return fmt.Errorf("cli agent %s failed: %w\nstderr: %s", agent, err, tail)
	}
	return fmt.Errorf("cli agent %s failed: %w", agent, err)
}

func parseClaudeOutput(stdout string) (string, provider.Usage) {
	var parsed struct {
		Result string `json:"result"`
		Usage  *struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	trimmed := strings.TrimSpace(stdout)
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return trimmed, provider.Usage{}
	}
	var usage provider.Usage
	if parsed.Usage != nil {
		usage.InputTokens = parsed.Usage.InputTokens
		usage.OutputTokens = parsed.Usage.OutputTokens
	}
	if parsed.Result != "" {
		return parsed.Result, usage
	}
	return trimmed, usage
}

func parseCodexOutput(stdout string) (string, provider.Usage) {
	var (
		lastText string
		usage    provider.Usage
	)
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var evt struct {
			Type string `json:"type"`
			Item *struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Usage *struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(line), &evt); err != nil {
			continue
		}
		if evt.Type == "item.completed" && evt.Item != nil && evt.Item.Type == "agent_message" {
			lastText = evt.Item.Text
		}
		if evt.Usage != nil {
			usage.InputTokens = evt.Usage.InputTokens
			usage.OutputTokens = evt.Usage.OutputTokens
		}
	}
	return lastText, usage
}

func parseAgyOutput(stdout string) (string, provider.Usage, error) {
	var (
		deltaBuf     strings.Builder
		resultStatus string
		resultResp   string
		usage        provider.Usage
	)
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var evt struct {
			Type       string `json:"type"`
			Event      string `json:"event"`
			StepUpdate *struct {
				StepType  string `json:"step_type"`
				TextDelta string `json:"text_delta"`
			} `json:"step_update"`
			Result *struct {
				Status   string `json:"status"`
				Response string `json:"response"`
				Usage    *struct {
					InputTokens  int `json:"input_tokens"`
					OutputTokens int `json:"output_tokens"`
				} `json:"usage"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &evt); err != nil {
			continue
		}
		if evt.StepUpdate != nil && evt.StepUpdate.StepType == "agent_response" {
			deltaBuf.WriteString(evt.StepUpdate.TextDelta)
		}
		if evt.Result != nil {
			resultStatus = evt.Result.Status
			resultResp = evt.Result.Response
			if evt.Result.Usage != nil {
				usage.InputTokens = evt.Result.Usage.InputTokens
				usage.OutputTokens = evt.Result.Usage.OutputTokens
			}
		}
	}
	if resultStatus != "SUCCESS" {
		return "", usage, fmt.Errorf("cli agent agy returned non-SUCCESS status %q", resultStatus)
	}
	if deltaBuf.Len() > 0 {
		return deltaBuf.String(), usage, nil
	}
	return resultResp, usage, nil
}
