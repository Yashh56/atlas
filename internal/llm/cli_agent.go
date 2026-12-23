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
	"sync"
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

const unsafeCmdChars = "&|<>^%!\""

func quoteCmdArg(s string) string {
	if s == "" || strings.ContainsAny(s, " \t") {
		return `"` + s + `"`
	}
	return s
}

func buildCmdShimCommandLine(name string, args []string) string {
	var b strings.Builder
	b.WriteString(`cmd.exe /d /c "`)
	b.WriteString(quoteCmdArg(name))
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(quoteCmdArg(a))
	}
	b.WriteByte('"')
	return b.String()
}

func agentNameFromBinary(name string) string {
	base := strings.ToLower(filepath.Base(name))
	return strings.TrimSuffix(base, strings.ToLower(filepath.Ext(base)))
}

var commonAllowedEnvKeys = map[string]bool{
	"PATH":                true,
	"PATHEXT":             true,
	"HOME":                true,
	"USERPROFILE":         true,
	"HOMEDRIVE":           true,
	"HOMEPATH":            true,
	"TMP":                 true,
	"TEMP":                true,
	"TMPDIR":              true,
	"SYSTEMROOT":          true,
	"WINDIR":              true,
	"COMSPEC":             true,
	"USER":                true,
	"USERNAME":            true,
	"LOGNAME":             true,
	"SHELL":               true,
	"LANG":                true,
	"LC_ALL":              true,
	"LC_CTYPE":            true,
	"TERM":                true,
	"COLORTERM":           true,
	"NO_COLOR":            true,
	"APPDATA":             true,
	"LOCALAPPDATA":        true,
	"PROGRAMDATA":         true,
	"PROGRAMFILES":        true,
	"PROGRAMFILES(X86)":   true,
	"XDG_CONFIG_HOME":     true,
	"XDG_DATA_HOME":       true,
	"XDG_CACHE_HOME":      true,
	"XDG_STATE_HOME":      true,
	"SSL_CERT_FILE":       true,
	"SSL_CERT_DIR":        true,
	"NODE_EXTRA_CA_CERTS": true,
	"HTTP_PROXY":          true,
	"HTTPS_PROXY":         true,
	"NO_PROXY":            true,
}

func isAllowedAgentEnvKey(agent, key string) bool {
	upper := strings.ToUpper(key)
	if commonAllowedEnvKeys[upper] {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude":
		return strings.HasPrefix(upper, "ANTHROPIC_") || strings.HasPrefix(upper, "CLAUDE_")
	case "codex":
		return upper == "OPENAI_API_KEY" || upper == "OPENAI_BASE_URL" || upper == "CODEX_HOME" || strings.HasPrefix(upper, "CODEX_")
	case "agy":
		return upper == "GEMINI_API_KEY" || upper == "GOOGLE_API_KEY" || upper == "AGY_HOME" || strings.HasPrefix(upper, "AGY_") || strings.HasPrefix(upper, "ANTIGRAVITY_")
	default:
		return false
	}
}

func buildScopedAgentEnv(agent string, baseEnv, extra []string) []string {
	out := make([]string, 0, len(extra)+32)
	idxByKey := make(map[string]int, len(extra)+32)
	set := func(entry string) {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			return
		}
		upper := strings.ToUpper(k)
		if idx, exists := idxByKey[upper]; exists {
			out[idx] = entry
			return
		}
		idxByKey[upper] = len(out)
		out = append(out, entry)
	}

	for _, entry := range baseEnv {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		if isAllowedAgentEnvKey(agent, k) {
			set(entry)
		}
	}
	for _, entry := range extra {
		set(entry)
	}
	return out
}

func (execAgentCommandRunner) Run(ctx context.Context, dir string, env []string, stdin string, name string, args ...string) (string, string, error) {
	cmdName := name
	cmdArgs := args
	isCmdShim := false
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(name))
		if ext == ".cmd" || ext == ".bat" {
			if strings.ContainsAny(name, unsafeCmdChars) {
				return "", "", fmt.Errorf("shim path %q contains characters unsafe for Windows batch execution", name)
			}
			if strings.ContainsAny(dir, unsafeCmdChars) {
				return "", "", fmt.Errorf("workspace path %q contains characters unsafe for Windows batch shim %s", dir, name)
			}
			for _, a := range args {
				if strings.ContainsAny(a, unsafeCmdChars) {
					return "", "", fmt.Errorf("argument %q contains characters unsafe for Windows batch shim %s", a, name)
				}
			}
			cmdName = "cmd.exe"
			cmdArgs = nil
			isCmdShim = true
		}
	}

	cmd := exec.CommandContext(ctx, cmdName, cmdArgs...)
	if isCmdShim {
		configureCmdShim(cmd, name, args)
	}
	configureCmdProcess(cmd)
	cmd.Dir = dir
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = buildScopedAgentEnv(agentNameFromBinary(name), os.Environ(), env)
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

	mu        sync.Mutex
	sessionID string
	prevUsage provider.Usage
}

// HasSession reports whether a resumable CLI session ID has been recorded.
func (m *CLIAgentModel) HasSession() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessionID != ""
}

func (m *CLIAgentModel) resetSession() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessionID = ""
	m.prevUsage = provider.Usage{}
}

func normalizeUsageTotal(u provider.Usage) provider.Usage {
	if u.TotalTokens == 0 && (u.InputTokens > 0 || u.OutputTokens > 0) {
		u.TotalTokens = u.InputTokens + u.OutputTokens
	}
	return u
}

func usageDelta(cur, prev provider.Usage) provider.Usage {
	in := cur.InputTokens - prev.InputTokens
	if in < 0 {
		in = 0
	}
	out := cur.OutputTokens - prev.OutputTokens
	if out < 0 {
		out = 0
	}
	total := cur.TotalTokens - prev.TotalTokens
	if total < 0 {
		total = 0
	}
	return provider.Usage{
		InputTokens:  in,
		OutputTokens: out,
		TotalTokens:  total,
	}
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

	m.mu.Lock()
	sessionID := m.sessionID
	prevUsage := m.prevUsage
	m.mu.Unlock()
	resumed := sessionID != ""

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
			"--strict-mcp-config",
			"--tools", "",
		}
		if resumed {
			args = append(args, "--resume", sessionID)
		}
		env := []string{"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1"}
		stdout, stderr, runErr := runner.Run(runCtx, m.WorkspaceRoot, env, prompt, binary, args...)
		if runErr != nil {
			if resumed {
				m.resetSession()
			}
			return nil, formatRunnerError(agent, runErr, stderr)
		}
		var newSessionID string
		text, usage, newSessionID = parseClaudeOutput(stdout)
		if newSessionID != "" {
			m.mu.Lock()
			m.sessionID = newSessionID
			m.mu.Unlock()
		}

	case "codex":
		var args []string
		if resumed {
			args = []string{
				"exec", "resume",
				"--json",
				"--ignore-user-config",
				"--skip-git-repo-check",
				"-c", "sandbox_mode=read-only",
				"-c", "approval_policy=never",
				sessionID,
				"-",
			}
		} else {
			args = []string{
				"exec",
				"--json",
				"--ignore-user-config",
				"--cd", m.WorkspaceRoot,
				"--skip-git-repo-check",
				"-s", "read-only",
				"-c", "approval_policy=never",
				"-",
			}
		}
		stdout, stderr, runErr := runner.Run(runCtx, m.WorkspaceRoot, nil, prompt, binary, args...)
		if runErr != nil {
			if resumed {
				m.resetSession()
			}
			return nil, formatRunnerError(agent, runErr, stderr)
		}
		var newSessionID string
		text, usage, newSessionID = parseCodexOutput(stdout)
		rawUsage := normalizeUsageTotal(usage)
		m.mu.Lock()
		if newSessionID != "" {
			m.sessionID = newSessionID
		}
		m.prevUsage = rawUsage
		m.mu.Unlock()
		if resumed {
			usage = usageDelta(rawUsage, prevUsage)
		} else {
			usage = rawUsage
		}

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
		if resumed {
			args = append(args, "--conversation", sessionID)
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
			if resumed {
				m.resetSession()
			}
			return nil, formatRunnerError(agent, runErr, stderr)
		}
		var newSessionID string
		text, usage, newSessionID, err = parseAgyOutput(stdout)
		if err != nil {
			if resumed {
				m.resetSession()
			}
			return nil, err
		}
		rawUsage := normalizeUsageTotal(usage)
		m.mu.Lock()
		if newSessionID != "" {
			m.sessionID = newSessionID
		}
		m.prevUsage = rawUsage
		m.mu.Unlock()
		if resumed {
			usage = usageDelta(rawUsage, prevUsage)
		} else {
			usage = rawUsage
		}
	}

	usage = normalizeUsageTotal(usage)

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

func parseClaudeOutput(stdout string) (string, provider.Usage, string) {
	var parsed struct {
		Result    string `json:"result"`
		SessionID string `json:"session_id"`
		Usage     *struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	trimmed := strings.TrimSpace(stdout)
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return trimmed, provider.Usage{}, ""
	}
	var usage provider.Usage
	if parsed.Usage != nil {
		usage.InputTokens = parsed.Usage.InputTokens
		usage.OutputTokens = parsed.Usage.OutputTokens
	}
	if parsed.Result != "" {
		return parsed.Result, usage, parsed.SessionID
	}
	return trimmed, usage, parsed.SessionID
}

func parseCodexOutput(stdout string) (string, provider.Usage, string) {
	var (
		lastText string
		usage    provider.Usage
		threadID string
	)
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var evt struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
			Item     *struct {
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
		if evt.Type == "thread.started" && evt.ThreadID != "" {
			threadID = evt.ThreadID
		}
		if evt.Type == "item.completed" && evt.Item != nil && evt.Item.Type == "agent_message" {
			lastText = evt.Item.Text
		}
		if evt.Usage != nil {
			usage.InputTokens = evt.Usage.InputTokens
			usage.OutputTokens = evt.Usage.OutputTokens
		}
	}
	return lastText, usage, threadID
}

func parseAgyOutput(stdout string) (string, provider.Usage, string, error) {
	var (
		deltaBuf     strings.Builder
		resultStatus string
		resultResp   string
		usage        provider.Usage
		convID       string
	)
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var evt struct {
			Type           string `json:"type"`
			Event          string `json:"event"`
			ConversationID string `json:"conversation_id"`
			StepUpdate     *struct {
				StepType  string `json:"step_type"`
				TextDelta string `json:"text_delta"`
			} `json:"step_update"`
			Result *struct {
				Status         string `json:"status"`
				Response       string `json:"response"`
				ConversationID string `json:"conversation_id"`
				Usage          *struct {
					InputTokens  int `json:"input_tokens"`
					OutputTokens int `json:"output_tokens"`
				} `json:"usage"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &evt); err != nil {
			continue
		}
		if evt.ConversationID != "" {
			convID = evt.ConversationID
		}
		if evt.StepUpdate != nil && evt.StepUpdate.StepType == "agent_response" {
			deltaBuf.WriteString(evt.StepUpdate.TextDelta)
		}
		if evt.Result != nil {
			resultStatus = evt.Result.Status
			resultResp = evt.Result.Response
			if evt.Result.ConversationID != "" {
				convID = evt.Result.ConversationID
			}
			if evt.Result.Usage != nil {
				usage.InputTokens = evt.Result.Usage.InputTokens
				usage.OutputTokens = evt.Result.Usage.OutputTokens
			}
		}
	}
	if resultStatus != "SUCCESS" {
		return "", usage, convID, fmt.Errorf("cli agent agy returned non-SUCCESS status %q", resultStatus)
	}
	if deltaBuf.Len() > 0 {
		return deltaBuf.String(), usage, convID, nil
	}
	return resultResp, usage, convID, nil
}
