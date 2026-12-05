package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/build"
	"github.com/Yashh56/atlas/internal/session"
	"github.com/Yashh56/atlas/internal/state"
)

const buildTimeout = 5 * 60 * time.Second // 5 minutes

// buildJSON mirrors orchestrator.BuildState to avoid an import cycle.
type buildJSON struct {
	Command    string    `json:"command"`
	ExitCode   int       `json:"exit_code"`
	DurationMs int64     `json:"duration_ms"`
	LogPath    string    `json:"log_path"`
	StartedAt  time.Time `json:"started_at"`
}

// RunBuildCommand resolves the build command from framework/package-manager,
// executes it, streams output to a log file, and writes build.json.
type RunBuildCommand struct {
	WorkspaceRoot   string
	Framework       string
	PackageManager  string
	CommandOverride string
	// SessionDir is where build.json and logs/ will be written.
	SessionDir string
}

// Name returns the canonical tool identifier.
func (r RunBuildCommand) Name() string { return "run_build_command" }

// Execute runs the build, writes build.log and build.json.
func (r RunBuildCommand) Execute(ctx context.Context, s *session.Session) (ToolResult, error) {
	startedAt := time.Now().UTC()

	var cmdBin string
	var cmdArgs []string
	var commandStr string
	var cmdEnv []string
	var killProcessGroup bool

	if override := strings.TrimSpace(r.CommandOverride); override != "" {
		cmdBin, cmdArgs = shellCommand(override)
		commandStr = override
		killProcessGroup = true
		if venvDir := build.ResolveVenvBinDir(r.WorkspaceRoot); venvDir != "" {
			cmdEnv = []string{"PATH=" + venvDir + string(os.PathListSeparator) + os.Getenv("PATH")}
		}
	} else {
		// 1. Check for a custom build.sh script override first
		if _, err := os.Stat(filepath.Join(r.WorkspaceRoot, "build.sh")); err == nil {
			cmdBin = "bash"
			cmdArgs = []string{"build.sh"}
		} else {
			// 2. Resolve the command natively from framework
			var err error
			cmdBin, cmdArgs, err = build.ResolveBuildCommand(r.Framework, r.PackageManager)
			if err != nil {
				return ToolResult{
					Success:  false,
					Error:    err.Error(),
					Duration: time.Since(startedAt),
				}, nil
			}
		}

		// Check if package.json has a build script for JS/TS projects
		if r.PackageManager != "" && r.Framework != "go" {
			pkgPath := filepath.Join(r.WorkspaceRoot, "package.json")
			if data, err := os.ReadFile(pkgPath); err == nil {
				var pkg struct {
					Scripts map[string]string `json:"scripts"`
				}
				if err := json.Unmarshal(data, &pkg); err == nil {
					if pkg.Scripts["build"] == "" {
						return ToolResult{
							Success:  true,
							Output:   "no build required (no build script in package.json)",
							Duration: time.Since(startedAt),
						}, nil
					}
				}
			}
		}

		if cmdBin == "" {
			return ToolResult{
				Success:  true,
				Output:   "no build required",
				Duration: time.Since(startedAt),
			}, nil
		}

		if (r.Framework == "python" || r.Framework == "django" || r.Framework == "fastapi" || r.Framework == "flask") && cmdBin == "python" {
			cmdBin = build.ResolvePythonBinary(r.WorkspaceRoot, cmdBin)
		}

		commandStr = cmdBin + " " + strings.Join(cmdArgs, " ")
	}

	// Prepare log file.
	logsDir := filepath.Join(r.SessionDir, "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		return ToolResult{
			Success:  false,
			Error:    fmt.Sprintf("run_build_command: creating logs dir: %v", err),
			Duration: time.Since(startedAt),
		}, nil
	}
	logPath := filepath.Join(logsDir, "build.log")

	// Apply build timeout (wraps the parent context).
	buildCtx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()

	// Run via RunCommand, capturing combined output.
	rc := RunCommand{
		Command:          cmdBin,
		Args:             cmdArgs,
		Dir:              r.WorkspaceRoot,
		Env:              cmdEnv,
		KillProcessGroup: killProcessGroup,
	}
	result, _ := rc.Execute(buildCtx, s)

	duration := result.Duration

	// Write log file.
	if writeErr := os.WriteFile(logPath, []byte(result.Output), 0o644); writeErr != nil {
		return ToolResult{
			Success:  false,
			Error:    fmt.Sprintf("run_build_command: writing build log: %v", writeErr),
			Duration: duration,
		}, nil
	}

	// Determine exit code.
	exitCode := 0
	if !result.Success {
		exitCode = 1
		// Try to parse "exit code N" from the error string.
		var code int
		if n, _ := fmt.Sscanf(result.Error, "exit code %d", &code); n == 1 {
			exitCode = code
		}
	}

	// Persist build.json.
	bs := buildJSON{
		Command:    commandStr,
		ExitCode:   exitCode,
		DurationMs: duration.Milliseconds(),
		LogPath:    logPath,
		StartedAt:  startedAt,
	}
	if r.SessionDir != "" {
		if saveErr := state.SaveJSON(r.SessionDir, "build.json", bs); saveErr != nil {
			return ToolResult{
				Success:  false,
				Error:    fmt.Sprintf("run_build_command: saving build.json: %v", saveErr),
				Duration: duration,
			}, nil
		}
	}

	if !result.Success {
		return ToolResult{
			Success:  false,
			Output:   logPath,
			Error:    result.Error,
			Duration: duration,
		}, nil
	}

	return ToolResult{
		Success:  true,
		Output:   logPath,
		Duration: duration,
	}, nil
}

// TailLines returns the last n lines of text. Used by the orchestrator to
// populate the error.message field in planner.json without storing the whole log.
func TailLines(text string, n int) string {
	lines := strings.Split(text, "\n")
	if len(lines) <= n {
		return text
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

// ReadTailLines reads the last n lines of a file efficiently.
func ReadTailLines(path string, n int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
		if len(lines) > n {
			lines = lines[1:]
		}
	}
	return strings.Join(lines, "\n"), scanner.Err()
}

func shellCommand(command string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd", []string{"/C", command}
	}
	return "sh", []string{"-c", command}
}
