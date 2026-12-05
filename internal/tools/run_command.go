package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/session"
)

// RunCommand executes an arbitrary command and captures combined stdout+stderr.
type RunCommand struct {
	Command          string   // executable name or path
	Args             []string // arguments passed to the executable
	Dir              string   // working directory; "" means current directory
	Env              []string // additional environment variables ("KEY=VALUE") appended to os.Environ()
	KillProcessGroup bool     // kill the entire process group/tree on context cancellation
}

// Name returns the canonical tool identifier.
func (r RunCommand) Name() string { return "run_command" }

// Execute runs Command with Args in Dir, captures combined stdout+stderr, and
// returns a ToolResult. Context cancellation terminates the process. A non-zero
// exit code is represented as Success=false + Error string — it is not a Go
// error. Only infrastructure failures (e.g. exec not found, dir missing) cause
// a non-nil returned error.
func (r RunCommand) Execute(ctx context.Context, _ *session.Session) (ToolResult, error) {
	start := time.Now()

	cmdName := r.Command
	args := r.Args

	if runtime.GOOS == "windows" {
		// Look up the actual binary path
		if p, err := exec.LookPath(cmdName); err == nil {
			ext := strings.ToLower(filepath.Ext(p))
			if ext == ".cmd" || ext == ".bat" {
				// Prevent AutoRun scripts (like fastfetch) from failing the build
				args = append([]string{"/d", "/c", p}, r.Args...)
				cmdName = "cmd.exe"
			}
		}
	}

	cmd := exec.CommandContext(ctx, cmdName, args...)
	cmd.Dir = r.Dir
	cmd.WaitDelay = 3 * time.Second
	if len(r.Env) > 0 {
		cmd.Env = append(os.Environ(), r.Env...)
	}
	if r.KillProcessGroup {
		configureProcessGroup(cmd)
	}

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	runErr := cmd.Run()
	duration := time.Since(start)
	output := buf.String()

	if runErr == nil {
		return ToolResult{
			Success:  true,
			Output:   output,
			Duration: duration,
		}, nil
	}

	// If the process exited cleanly (code 0) and ctx wasn't cancelled, but a
	// descendant held stdout/stderr open past WaitDelay, treat it as success.
	// Output buffered up to WaitDelay is preserved and later descendant pipe
	// writes are dropped.
	if errors.Is(runErr, exec.ErrWaitDelay) && ctx.Err() == nil && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 0 {
		return ToolResult{
			Success:  true,
			Output:   output,
			Duration: duration,
		}, nil
	}

	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		// The command ran but exited with a non-zero code — not a Go error.
		return ToolResult{
			Success:  false,
			Output:   output,
			Error:    fmt.Sprintf("exit code %d", exitErr.ExitCode()),
			Duration: duration,
		}, nil
	}

	// Could not start the process (binary missing, bad dir, ctx cancelled, …).
	// Return as ToolResult so callers have a single result path.
	return ToolResult{
		Success:  false,
		Output:   output,
		Error:    runErr.Error(),
		Duration: duration,
	}, nil
}
