package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/audit"
	"github.com/Yashh56/atlas/internal/build"
	"github.com/Yashh56/atlas/internal/cliutil"
	"github.com/Yashh56/atlas/internal/config"
	"github.com/Yashh56/atlas/internal/credentials"
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/deploy/netlify"
	"github.com/Yashh56/atlas/internal/deploy/railway"
	"github.com/Yashh56/atlas/internal/deploy/render"
	"github.com/Yashh56/atlas/internal/deploy/vercel"
	"github.com/Yashh56/atlas/internal/llm"
	"github.com/Yashh56/atlas/internal/session"
	"github.com/Yashh56/atlas/internal/state"
	"github.com/Yashh56/atlas/internal/tools"
	"github.com/Yashh56/atlas/internal/workspace"
)

var (
	styleCheck = cliutil.IconSuccess
	styleArrow = cliutil.IconArrow
	styleCross = cliutil.IconError
	styleWarn  = cliutil.IconWarning
)

// Action defines the sequence of operations for the pipeline.
type Action string

const (
	ActionBuild         Action = "build"           // analyze → git validate → build, stop
	ActionTest          Action = "test"            // ...→ build → run tests, stop
	ActionDeploy        Action = "deploy"          // ...→ build → fix loop → deploy (today's default)
	ActionTestAndDeploy Action = "test-and-deploy" // ...→ build → fix loop → run tests → deploy
)

// IsDeploy returns true if the pipeline action involves deployment.
func (a Action) IsDeploy() bool {
	return a == ActionDeploy || a == ActionTestAndDeploy || a == "" // default is deploy
}

// RunOptions carries per-invocation flags from the CLI into the pipeline.
type RunOptions struct {
	AllowDirty          bool
	ModelOverride       string
	AgentOverride       string
	EnvironmentOverride string
	Action              Action
	IsInteractive       bool
	NonInteractive      bool
	OutputDir           string
	AutoRollback        bool
	DeployPatched       bool
	JSONMode            bool
	StrictEnv           bool
	BuildCommand        string
	TestCommand         string
	HealthCheck         deploy.HealthCheckOptions
}

func isGitHubPREvent() bool {
	ev := os.Getenv("GITHUB_EVENT_NAME")
	return ev == "pull_request" || ev == "pull_request_target"
}

func resolveDeployEnvironment(override, branch, providerName string, isHeadless, isPR bool) (env string, warning string, err error) {
	ov := strings.ToLower(strings.TrimSpace(override))
	if ov != "" {
		if ov != "preview" && ov != "production" {
			return "", "", fmt.Errorf("invalid environment %q: must be preview or production", override)
		}
		if ov == "preview" && strings.EqualFold(providerName, "render") {
			return "", "", fmt.Errorf("render does not support ad-hoc preview deployments via API; use --prod or Render PR previews")
		}
		return ov, "", nil
	}

	if isPR {
		if strings.EqualFold(providerName, "render") {
			return "", "", fmt.Errorf("render does not support ad-hoc preview deployments via API; pass --prod (or set environment: production in atlas.yaml) or use Render PR previews")
		}
		return "preview", "", nil
	}

	b := strings.TrimSpace(branch)
	if b == "main" || b == "master" {
		return "production", "", nil
	}
	if b == "" || b == "HEAD" {
		if isHeadless {
			return "", "", fmt.Errorf("cannot infer deployment environment for detached HEAD or unknown branch in headless mode; pass --prod or --preview (or set environment in atlas.yaml)")
		}
		return "production", "could not determine git branch; defaulting deployment environment to production", nil
	}
	if strings.EqualFold(providerName, "render") {
		return "", "", fmt.Errorf("render does not support ad-hoc preview deployments; pass --prod (or set environment: production in atlas.yaml) to deploy branch %q to production", b)
	}
	return "preview", "", nil
}

// PipelineSummary is emitted to stdout on run completion when JSONMode is enabled.
type PipelineSummary struct {
	Success        bool    `json:"success"`
	SessionID      string  `json:"session_id,omitempty"`
	Action         string  `json:"action"`
	Provider       string  `json:"provider,omitempty"`
	Framework      string  `json:"framework,omitempty"`
	PackageManager string  `json:"package_manager,omitempty"`
	CommitSHA      string  `json:"commit_sha,omitempty"`
	DeploymentURL  string  `json:"deployment_url,omitempty"`
	DurationSec    float64 `json:"duration_sec"`
	Error          string  `json:"error,omitempty"`
}

// Run executes the full Atlas pipeline by dispatching to modular steps.
func Run(ctx context.Context, workspacePath, providerName string, opts RunOptions) (runErr error) {
	startTime := time.Now()
	var sessID string
	var summaryFramework string
	var summaryPackageManager string
	var summaryCommitSHA string
	var summaryDepURL string

	cfg, ws, sess, sessDir, llmModel, provider, dep, err := executeSetup(ctx, workspacePath, providerName, opts)
	if err != nil {
		if opts.JSONMode {
			summary := PipelineSummary{
				Success:     false,
				Action:      string(opts.Action),
				Provider:    providerName,
				DurationSec: math.Round(time.Since(startTime).Seconds()*100) / 100,
				Error:       err.Error(),
			}
			if summary.Action == "" {
				summary.Action = string(ActionDeploy)
			}
			data, _ := json.MarshalIndent(summary, "", "  ")
			fmt.Println(string(data))
		}
		return err
	}
	sessID = sess.ID

	goal := string(opts.Action)
	if goal == "" {
		goal = string(ActionDeploy)
	}
	planner := NewPlanner(goal)
	_ = SavePlanner(sessDir, planner)

	// Update session status to running
	sess.Status = "running"
	_ = sess.Save(filepath.Join(ws.Root, ".atlas", "sessions"))

	var didStash bool
	defer func() {
		if runErr != nil {
			sess.Status = "failed"
		} else {
			sess.Status = "done"
		}
		_ = sess.Save(filepath.Join(ws.Root, ".atlas", "sessions"))

		if didStash {
			if !opts.JSONMode {
				cliutil.Info("Restoring stashed uncommitted changes...")
			}
			popCmd := tools.RunCommand{
				Command: "git",
				Args:    []string{"stash", "pop"},
				Dir:     workspacePath,
			}
			res, _ := popCmd.Execute(ctx, sess)
			if !opts.JSONMode {
				if !res.Success {
					fmt.Printf("%s Failed to pop stash automatically. Please run `git stash pop` manually to resolve any conflicts.\n", styleWarn)
				} else {
					fmt.Printf("%s Stash restored successfully.\n", styleCheck)
				}
			}
		}

		if opts.JSONMode {
			durationSec := math.Round(time.Since(startTime).Seconds()*100) / 100
			actionStr := string(opts.Action)
			if actionStr == "" {
				actionStr = string(ActionDeploy)
			}
			errStr := ""
			if runErr != nil {
				errStr = runErr.Error()
			}
			if dep != nil && dep.DeploymentURL != nil {
				summaryDepURL = *dep.DeploymentURL
			}
			summary := PipelineSummary{
				Success:        runErr == nil,
				SessionID:      sessID,
				Action:         actionStr,
				Provider:       providerName,
				Framework:      summaryFramework,
				PackageManager: summaryPackageManager,
				CommitSHA:      summaryCommitSHA,
				DeploymentURL:  summaryDepURL,
				DurationSec:    durationSec,
				Error:          errStr,
			}
			data, _ := json.MarshalIndent(summary, "", "  ")
			fmt.Println(string(data))
		} else {
			// Print token usage if tracking is enabled/recorded, even if zero.
			if planner != nil {
				fmt.Printf("\n%s Session Token Usage: %d total (%d prompt, %d completion)\n", styleCheck, planner.TokenUsage.TotalTokens, planner.TokenUsage.InputTokens, planner.TokenUsage.OutputTokens)
			}
		}
	}()

	commitSHA, framework, packageManager, newDidStash, runErr := executeAnalyzeAndValidate(ctx, ws, sess, sessDir, planner, providerName, opts)
	didStash = newDidStash
	summaryFramework = framework
	summaryPackageManager = packageManager
	if commitSHA != nil {
		summaryCommitSHA = *commitSHA
	}
	if runErr != nil {
		return runErr
	}

	if dep != nil {
		branch := ""
		if proj, loadErr := LoadProject(sessDir); loadErr == nil && proj != nil && proj.Git.Branch != nil {
			branch = *proj.Git.Branch
		}
		isHeadless := opts.NonInteractive || opts.JSONMode
		env, envWarn, envErr := resolveDeployEnvironment(opts.EnvironmentOverride, branch, providerName, isHeadless, isGitHubPREvent())
		if envErr != nil {
			return envErr
		}
		if envWarn != "" {
			if opts.JSONMode {
				fmt.Fprintf(os.Stderr, "warning: %s\n", envWarn)
			} else {
				fmt.Printf("%s %s\n", styleWarn, envWarn)
			}
		}
		dep.Environment = env
		_ = SaveDeployment(sessDir, dep)
	}

	runErr = executeBuildLoop(ctx, ws, sess, sessDir, planner, llmModel, commitSHA, framework, packageManager, providerName, opts)
	if runErr != nil {
		return runErr
	}

	if opts.Action == ActionBuild {
		if !opts.JSONMode {
			fmt.Printf("%s Action 'build' complete. Stopping before tests or deploy.\n", styleCheck)
		}
		planner.CurrentStep = "done"
		_ = SavePlanner(sessDir, planner)
		return nil
	}

	if opts.Action == ActionTest || opts.Action == ActionTestAndDeploy {
		runErr = executeTests(ctx, ws, sess, sessDir, planner, framework, packageManager, opts)
		if runErr != nil {
			return runErr
		}
		if opts.Action == ActionTest {
			if !opts.JSONMode {
				fmt.Printf("%s Action 'test' complete. Stopping before deploy.\n", styleCheck)
			}
			planner.CurrentStep = "done"
			_ = SavePlanner(sessDir, planner)
			return nil
		}
	}

	runErr = executeDeploy(ctx, ws, sessDir, planner, cfg, dep, provider, providerName, opts)
	if dep != nil && dep.DeploymentURL != nil {
		summaryDepURL = *dep.DeploymentURL
	}
	return runErr
}

func ensureAtlasGitignore(wsRoot string) {
	atlasDir := filepath.Join(wsRoot, ".atlas")
	_ = os.MkdirAll(atlasDir, 0755)
	gitignorePath := filepath.Join(atlasDir, ".gitignore")
	if _, err := os.Stat(gitignorePath); os.IsNotExist(err) {
		_ = os.WriteFile(gitignorePath, []byte("*\n"), 0644)
	}
}

func executeSetup(ctx context.Context, workspacePath, providerName string, opts RunOptions) (
	cfg *config.Config,
	ws *workspace.Workspace,
	sess *session.Session,
	sessDir string,
	llmModel llm.Model,
	provider deploy.Provider,
	dep *DeploymentState,
	err error,
) {
	ensureAtlasGitignore(workspacePath)
	cfg, err = config.Load(filepath.Join(workspacePath, ".atlas", "config.json"))
	if err != nil {
		err = fmt.Errorf("orchestrator: loading config: %w", err)
		return
	}
	if !opts.JSONMode {
		fmt.Printf("%s\n", cliutil.FormatSuccess("Config", "loaded"))
	}

	ws, err = workspace.Resolve(workspacePath)
	if err != nil {
		err = fmt.Errorf("orchestrator: resolving workspace: %w", err)
		return
	}
	if !ws.Exists {
		err = fmt.Errorf("orchestrator: workspace path %q does not exist", workspacePath)
		return
	}
	if !opts.JSONMode {
		fmt.Printf("%s\n", cliutil.FormatSuccess("Workspace", "resolved"))
	}

	store, storeErr := credentials.Open()
	if storeErr != nil && !opts.JSONMode {
		fmt.Printf("%s Could not open credential store: %v — continuing without it\n\n", styleWarn, storeErr)
	}

	if opts.AgentOverride != "" {
		if opts.ModelOverride != "" {
			err = fmt.Errorf("cannot combine --agent and --model")
			return
		}
		llmModel, err = llm.ResolveCLIAgent(opts.AgentOverride, ws.Root)
		if err != nil {
			err = fmt.Errorf("orchestrator: resolving CLI agent: %w", err)
			return
		}
		if !opts.JSONMode {
			fmt.Printf("%s\n\n", cliutil.FormatSuccess("Model", llmModel.ModelID()))
		}
	} else if strings.EqualFold(opts.ModelOverride, "none") {
		llmModel = nil
		if !opts.JSONMode {
			fmt.Printf("%s\n\n", cliutil.FormatSuccess("Model", "none (AI self-healing disabled)"))
		}
	} else if opts.ModelOverride == "" {
		var resolveErr error
		llmModel, resolveErr = llm.ResolveModel(cfg, store)
		if resolveErr != nil {
			llmModel = nil
			if !opts.JSONMode {
				fmt.Printf("%s\n\n", cliutil.FormatSuccess("Model", "none (AI self-healing disabled)"))
			}
		} else if !opts.JSONMode {
			fmt.Printf("%s\n\n", cliutil.FormatSuccess("Model", llmModel.ModelID()))
		}
	} else {
		cfg.LLMProvider = opts.ModelOverride
		cfg.DefaultModel = ""
		llmModel, err = llm.ResolveModel(cfg, store)
		if err != nil {
			err = fmt.Errorf("orchestrator: resolving LLM model: %w", err)
			return
		}
		if !opts.JSONMode {
			fmt.Printf("%s\n\n", cliutil.FormatSuccess("Model", llmModel.ModelID()))
		}
	}

	if providerName != "" && opts.Action.IsDeploy() {
		registry := deploy.NewRegistry()
		registry.Register(&vercel.VercelProvider{})
		registry.Register(&render.RenderProvider{})
		registry.Register(&netlify.NetlifyProvider{})
		registry.Register(&railway.RailwayProvider{})

		var ok bool
		provider, ok = registry.Get(providerName)
		if !ok {
			err = fmt.Errorf("orchestrator: provider %q not supported yet", providerName)
			return
		}

		switch providerName {
		case "vercel":
			if !opts.JSONMode {
				fmt.Printf("%s Checking Vercel authentication...\n", styleArrow)
			}
			if authErr := vercel.EnsureVercelAuth(ctx, store, cfg, deploy.OSCommandRunner{}); authErr != nil {
				err = fmt.Errorf("Vercel auth failed: %w", authErr)
				return
			}
		case "render":
			if !opts.JSONMode {
				fmt.Printf("%s Checking Render authentication...\n", styleArrow)
			}
			if authErr := render.EnsureRenderAuth(ctx, store, cfg, deploy.OSCommandRunner{}); authErr != nil {
				err = fmt.Errorf("Render auth failed: %w", authErr)
				return
			}
		case "netlify":
			if !opts.JSONMode {
				fmt.Printf("%s Checking Netlify authentication...\n", styleArrow)
			}
			if authErr := netlify.EnsureNetlifyAuth(ctx, store, cfg, deploy.OSCommandRunner{}); authErr != nil {
				err = fmt.Errorf("Netlify auth failed: %w", authErr)
				return
			}
		case "railway":
			if !opts.JSONMode {
				fmt.Printf("%s Checking Railway authentication...\n", styleArrow)
			}
			if authErr := railway.EnsureRailwayAuth(ctx, store, cfg, deploy.OSCommandRunner{}); authErr != nil {
				err = fmt.Errorf("Railway auth failed: %w", authErr)
				return
			}
		}
	}

	sessionsDir := filepath.Join(ws.Root, ".atlas", "sessions")
	sess = session.New(ws.Root)
	if err = sess.Save(sessionsDir); err != nil {
		err = fmt.Errorf("orchestrator: saving session: %w", err)
		return
	}

	sessDir = session.SessionDir(sessionsDir, sess.ID)

	if opts.Action.IsDeploy() {
		dep = NewDeployment(providerName)
		_ = SaveDeployment(sessDir, dep)
	}

	var proj ProjectState
	if p, err := LoadProject(filepath.Join(ws.Root, ".atlas")); err == nil {
		proj = *p
	}
	_ = SaveProject(sessDir, &proj)

	if !opts.JSONMode {
		fmt.Printf("%s\n\n", cliutil.FormatSuccess("Session", sess.ID))
	}
	return
}

func executeAnalyzeAndValidate(
	ctx context.Context, ws *workspace.Workspace, sess *session.Session,
	sessDir string, planner *PlannerState, providerName string, opts RunOptions,
) (*string, string, string, bool, error) {

	planner.CurrentStep = "analyze_project"

	var spinner *cliutil.Spinner
	if !opts.JSONMode {
		spinner = cliutil.StartSpinner("Analyzing project...")
	}

	analyzeTool := tools.AnalyzeProject{WorkspaceRoot: ws.Root, SessionDir: sessDir}
	analyzeResult, err := analyzeTool.Execute(ctx, sess)

	if !opts.JSONMode && spinner != nil {
		spinner.Stop()
	}

	if err != nil {
		return nil, "", "", false, fmt.Errorf("orchestrator: analyze_project: %w", err)
	}
	if analyzeResult.Success {
		if !opts.JSONMode {
			fmt.Printf("%s\n", cliutil.FormatSuccess("Analysis", analyzeResult.Output))
		}
		planner.Completed = append(planner.Completed, "analyze_project")

		// Fail closed on unsupported Python frameworks before proceeding
		if proj, err := LoadProject(sessDir); err == nil && proj != nil {
			if providerName == "netlify" && (proj.NetlifySiteID == nil || *proj.NetlifySiteID == "") {
				if rootProj, rErr := LoadProject(filepath.Join(ws.Root, ".atlas")); rErr == nil && rootProj != nil && rootProj.NetlifySiteID != nil && *rootProj.NetlifySiteID != "" {
					siteID := *rootProj.NetlifySiteID
					proj.NetlifySiteID = &siteID
					_ = SaveProject(sessDir, proj)
				}
			}
			framework := ""
			if proj.Framework != nil {
				framework = *proj.Framework
			}
			language := ""
			if proj.Language != nil {
				language = *proj.Language
			}
			var pythonFrameworksSupportedByRender = map[string]bool{"django": true}
			if language == "python" && providerName == "render" && !pythonFrameworksSupportedByRender[framework] {
				return nil, "", "", false, fmt.Errorf("Atlas can deploy Python only as Django on Render — %s is not supported yet", framework)
			}
		}
	}

	planner.CurrentStep = "git_validate"

	if !opts.JSONMode {
		spinner = cliutil.StartSpinner("Validating git repository...")
	}

	gitVal := tools.GitValidate{WorkspaceRoot: ws.Root, GitRoot: ws.GitRoot, SessionDir: sessDir, Provider: providerName}
	gitResult, err := gitVal.Execute(ctx, sess)

	if !opts.JSONMode && spinner != nil {
		spinner.Stop()
	}

	if err != nil {
		return nil, "", "", false, fmt.Errorf("orchestrator: git_validate: %w", err)
	}
	if !gitResult.Success {
		planner.Failed = append(planner.Failed, "git_validate")
		_ = SavePlanner(sessDir, planner)
		return nil, "", "", false, fmt.Errorf("git validation failed: %s", gitResult.Error)
	}

	if gitResult.Success && gitResult.Output != "no_git_repo" {
		if !opts.JSONMode {
			fmt.Printf("%s\n", cliutil.FormatSuccess("Git", gitResult.Output))
			if proj, err := LoadProject(sessDir); err == nil && proj != nil {
				if proj.Git.Branch != nil && *proj.Git.Branch != "" {
					fmt.Printf("%s\n", cliutil.FormatSuccess("Branch", *proj.Git.Branch))
				}
				if proj.Git.CommitSHA != nil && *proj.Git.CommitSHA != "" {
					sha := *proj.Git.CommitSHA
					if len(sha) > 7 {
						sha = sha[:7]
					}
					fmt.Printf("%s\n", cliutil.FormatSuccess("Commit", sha))
				}
				if proj.Git.Remote != nil && *proj.Git.Remote != "" {
					fmt.Printf("%s\n", cliutil.FormatSuccess("Remote", *proj.Git.Remote))
				}
			}
			fmt.Println()
		}
		planner.Completed = append(planner.Completed, "git_validate")

		if gitResult.Output == "is_clean:false" && !opts.AllowDirty {
			if opts.Action.IsDeploy() {
				if !opts.IsInteractive || opts.JSONMode {
					_ = SavePlanner(sessDir, planner)
					return nil, "", "", false, fmt.Errorf("Working tree has uncommitted changes. Commit or stash them, or re-run with --allow-dirty")
				}

				choice := PromptDirtyDeploy(providerName, os.Stdin, os.Stdout)
				switch choice {
				case 1:
					fmt.Printf("%s Committing fixes...\n", styleArrow)
					commitCmd := tools.RunCommand{
						Command: "git",
						Args:    []string{"commit", "-am", "chore: auto-commit before deploy"},
						Dir:     ws.Root,
					}
					commitCmd.Execute(ctx, sess)

					fmt.Printf("%s Pushing fixes to remote...\n", styleArrow)
					pushCmd := tools.RunCommand{
						Command: "git",
						Args:    []string{"push"},
						Dir:     ws.Root,
					}
					pushRes, pushErr := pushCmd.Execute(ctx, sess)
					if pushErr != nil || !pushRes.Success {
						return nil, "", "", false, fmt.Errorf("failed to push changes to remote: %s", pushRes.Error)
					}
					fmt.Printf("%s Fixes committed and pushed successfully!\n", styleCheck)

					// Re-validate to get the new commit SHA
					gitVal.Execute(ctx, sess)
					if proj, err := LoadProject(sessDir); err == nil && proj != nil && proj.Git.CommitSHA != nil && *proj.Git.CommitSHA != "" {
						sha := *proj.Git.CommitSHA
						if len(sha) > 7 {
							sha = sha[:7]
						}
						fmt.Printf("%s\n\n", cliutil.FormatSuccess("New Commit", sha))
					} else {
						fmt.Println()
					}
				case 2:
					if strings.ToLower(providerName) != "vercel" {
						fmt.Printf("%s Stashing uncommitted changes...\n", styleArrow)
						stashCmd := tools.RunCommand{
							Command: "git",
							Args:    []string{"stash", "push", "-u", "-m", "atlas pre-deploy stash"},
							Dir:     ws.Root,
						}
						stashRes, stashErr := stashCmd.Execute(ctx, sess)
						if stashErr == nil && stashRes.Success {
							_, _ = gitVal.Execute(ctx, sess)
						}

						// Load project state so we return the framework/package manager
						var commitSHA *string
						proj, _ := LoadProject(sessDir)
						if proj != nil && proj.Git.CommitSHA != nil {
							commitSHA = proj.Git.CommitSHA
						}
						framework := ""
						if proj != nil && proj.Framework != nil {
							framework = *proj.Framework
						}
						packageManager := ""
						if proj != nil && proj.PackageManager != nil {
							packageManager = *proj.PackageManager
						}

						return commitSHA, framework, packageManager, true, nil
					}
				case 3:
					return nil, "", "", false, fmt.Errorf("deployment cancelled due to uncommitted changes")
				}
			}
		}
	} else if gitResult.Success && gitResult.Output == "no_git_repo" {
		if !opts.JSONMode {
			fmt.Printf("%s Git: workspace is not inside a git repository — skipping git validation\n\n", styleWarn)
		}
	}

	var commitSHA *string
	proj, _ := LoadProject(sessDir)
	if proj != nil && proj.Git.CommitSHA != nil {
		commitSHA = proj.Git.CommitSHA
	}

	framework := ""
	if proj != nil && proj.Framework != nil {
		framework = *proj.Framework
	}
	packageManager := ""
	if proj != nil && proj.PackageManager != nil {
		packageManager = *proj.PackageManager
	}

	return commitSHA, framework, packageManager, false, nil
}

// NormalizeErrorSignature computes a deterministic hash of the normalized error log.
// It trims whitespace to identify identical failure signatures across patch cycles.
func NormalizeErrorSignature(raw string) string {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) > 40 {
		lines = lines[len(lines)-40:]
	}
	var cleaned []string
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" {
			continue
		}
		cleaned = append(cleaned, trimmed)
	}
	joined := strings.Join(cleaned, "\n")
	h := sha256.Sum256([]byte(joined))
	return hex.EncodeToString(h[:])
}

// buildCreatedFilesDiff renders unified new-file diffs for AI-created files
// without modifying the git index.
func buildCreatedFilesDiff(wsRoot string, created []string) string {
	var b strings.Builder
	for _, rel := range created {
		absPath, cleanRel, err := tools.ResolveWorkspacePath(wsRoot, rel)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(absPath)
		if err != nil {
			continue
		}
		slashRel := filepath.ToSlash(cleanRel)
		fmt.Fprintf(&b, "diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n", slashRel, slashRel, slashRel)
		content := string(data)
		if content == "" {
			continue
		}
		lines := strings.Split(content, "\n")
		if lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(lines))
		for _, line := range lines {
			b.WriteByte('+')
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// revertBackups restores any files snapshotted in the session backups directory
// and removes any newly created files recorded during the session.
func revertBackups(wsRoot, sessDir string) error {
	var errs []error
	backupDir := filepath.Join(sessDir, "backups")
	if _, err := os.Stat(backupDir); err == nil {
		if walkErr := filepath.Walk(backupDir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				errs = append(errs, fmt.Errorf("walk backup %s: %w", path, err))
				return nil
			}
			if info.IsDir() {
				return nil
			}
			rel, relErr := filepath.Rel(backupDir, path)
			if relErr != nil {
				errs = append(errs, fmt.Errorf("relative path for backup %s: %w", path, relErr))
				return nil
			}
			targetPath, _, pathErr := tools.ResolveWorkspacePath(wsRoot, rel)
			if pathErr != nil {
				errs = append(errs, fmt.Errorf("invalid backup path %s: %w", rel, pathErr))
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				errs = append(errs, fmt.Errorf("read backup %s: %w", rel, readErr))
				return nil
			}
			if writeErr := os.WriteFile(targetPath, data, info.Mode()); writeErr != nil {
				errs = append(errs, fmt.Errorf("restore %s: %w", rel, writeErr))
			}
			return nil
		}); walkErr != nil {
			errs = append(errs, fmt.Errorf("walk backups: %w", walkErr))
		}
	} else if !os.IsNotExist(err) {
		errs = append(errs, fmt.Errorf("stat backups: %w", err))
	}

	created, loadErr := tools.LoadCreatedFiles(sessDir)
	if loadErr != nil {
		errs = append(errs, fmt.Errorf("load created files record: %w", loadErr))
	} else {
		for _, rel := range created {
			targetPath, _, pathErr := tools.ResolveWorkspacePath(wsRoot, rel)
			if pathErr != nil {
				errs = append(errs, fmt.Errorf("invalid created file path %s: %w", rel, pathErr))
				continue
			}
			if err := os.Remove(targetPath); err != nil && !os.IsNotExist(err) {
				errs = append(errs, fmt.Errorf("remove created file %s: %w", rel, err))
				continue
			}
			if recErr := tools.RemoveCreatedFileRecord(sessDir, rel); recErr != nil {
				errs = append(errs, fmt.Errorf("remove created file record %s: %w", rel, recErr))
			}
		}
	}

	return errors.Join(errs...)
}

func executeBuildLoop(
	ctx context.Context, ws *workspace.Workspace, sess *session.Session, sessDir string,
	planner *PlannerState, llmModel llm.Model, commitSHA *string, framework, packageManager, providerName string, opts RunOptions,
) error {
	buildSuccess := false
	var prevBuildErrorSig string
	var patchApplied bool
	anyPatchApplied := false
	stuckCount := 0
	totalBuildAttempts := 0
	const maxTotalBuildAttempts = 5
	totalLLMFixes := 0
	const maxTotalLLMFixes = 8
	const maxLLMFixes = 4
	var lastPatchError string   // last patch-application error to pass to the next LLM call
	var forceIncludeFile string // file most recently targeted by a fix; always included in next LLM prompt

	// Django precondition checks: fail fast before loop
	if framework == "django" {
		chk := tools.CheckDjango{
			WorkspaceRoot:   ws.Root,
			IsDeploy:        opts.Action.IsDeploy(),
			ProviderName:    providerName,
			HealthCheckPath: opts.HealthCheck.Path,
		}
		if res, err := chk.Execute(ctx, sess); err != nil {
			return err
		} else if !res.Success {
			if !opts.JSONMode {
				fmt.Printf("\n%s\n", res.Error)
			}
			return fmt.Errorf("django preconditions failed: %s", res.Error)
		}
	}

	// Install dependencies before starting the build loop
	if framework == "go" {
		if !opts.JSONMode {
			fmt.Printf("%s Fetching dependencies (go mod tidy & download)...\n", styleArrow)
		}
		tools.RunCommand{Command: "go", Args: []string{"mod", "tidy"}, Dir: ws.Root}.Execute(ctx, sess)
		tools.RunCommand{Command: "go", Args: []string{"mod", "download"}, Dir: ws.Root}.Execute(ctx, sess)
	}

	pkgPath := filepath.Join(ws.Root, "package.json")
	if _, err := os.Stat(pkgPath); err == nil && packageManager != "" {
		nodeModulesPath := filepath.Join(ws.Root, "node_modules")
		if _, err := os.Stat(nodeModulesPath); os.IsNotExist(err) {
			if !opts.JSONMode {
				fmt.Printf("%s node_modules not found. Installing dependencies (%s install)...\n", styleArrow, packageManager)
			}
			res, cmdErr := tools.RunCommand{Command: packageManager, Args: []string{"install"}, Dir: ws.Root}.Execute(ctx, sess)
			if cmdErr != nil {
				return fmt.Errorf("failed to install dependencies: %w", cmdErr)
			}
			if !res.Success {
				return fmt.Errorf("failed to install dependencies: %s", res.Error)
			}
		} else if framework == "node" {
			if !opts.JSONMode {
				fmt.Printf("%s Installing dependencies (%s install)...\n", styleArrow, packageManager)
			}
			tools.RunCommand{Command: packageManager, Args: []string{"install"}, Dir: ws.Root}.Execute(ctx, sess)
		}
	} else if framework == "python" || framework == "django" || framework == "fastapi" || framework == "flask" {
		reqPath := filepath.Join(ws.Root, "requirements.txt")
		if _, err := os.Stat(reqPath); os.IsNotExist(err) {
			return fmt.Errorf("No requirements.txt found. Activate your project's virtual environment and run: pip freeze > requirements.txt")
		}

		if _, err := os.Stat(filepath.Join(ws.Root, ".venv")); os.IsNotExist(err) {
			if !opts.JSONMode {
				fmt.Printf("%s Creating Python virtual environment (.venv)...\n", styleArrow)
			}
			pyCmd := build.ResolvePythonBinary(ws.Root, "python")
			res, err := tools.RunCommand{Command: pyCmd, Args: []string{"-m", "venv", ".venv"}, Dir: ws.Root}.Execute(ctx, sess)
			if err != nil {
				return fmt.Errorf("failed to execute virtual environment creation: %v", err)
			}
			if !res.Success {
				return fmt.Errorf("failed to create python virtual environment: %s", res.Error)
			}
		}

		pythonCmd := build.ResolvePythonBinary(ws.Root, "python")
		if !opts.JSONMode {
			fmt.Printf("%s Installing dependencies (python -m pip install -r requirements.txt)...\n", styleArrow)
		}
		res, err := tools.RunCommand{Command: pythonCmd, Args: []string{"-m", "pip", "install", "-r", "requirements.txt"}, Dir: ws.Root}.Execute(ctx, sess)
		if err != nil {
			return fmt.Errorf("failed to execute dependency installation: %v", err)
		}
		if !res.Success {
			return fmt.Errorf("failed to install python dependencies: %s", res.Error)
		}
	}

	deterministicInstallAttempted := false
	for {
		totalBuildAttempts++
		if totalBuildAttempts > maxTotalBuildAttempts {
			if !opts.JSONMode {
				fmt.Printf("%s Exhausted total build limit (%d attempts). Escalating and reverting changes...\n", styleArrow, maxTotalBuildAttempts)
			}
			if rbErr := revertBackups(ws.Root, sessDir); rbErr != nil && !opts.JSONMode {
				fmt.Printf("%s Warning: rollback incomplete: %v\n", styleWarn, rbErr)
			}
			planner.CurrentStep = "escalated"
			_ = SavePlanner(sessDir, planner)
			return fmt.Errorf("build failed and reached maximum total build attempts (%d)", maxTotalBuildAttempts)
		}

		planner.CurrentStep = "run_build_command"
		_ = SavePlanner(sessDir, planner)

		var spinner *cliutil.Spinner
		if !opts.JSONMode {
			spinner = cliutil.StartSpinner("Running build command...")
		}

		var buildResult tools.ToolResult
		var err error

		if framework == "django" && opts.BuildCommand == "" {
			valTool := tools.ValidateDjangoBuild{
				WorkspaceRoot: ws.Root,
				SessionDir:    sessDir,
				VenvPath:      filepath.Join(sessDir, "ephemeral-venv"),
			}
			buildResult, err = valTool.Execute(ctx, sess)
		} else {
			buildTool := tools.RunBuildCommand{
				WorkspaceRoot:   ws.Root,
				Framework:       framework,
				PackageManager:  packageManager,
				CommandOverride: opts.BuildCommand,
				SessionDir:      sessDir,
			}
			buildResult, err = buildTool.Execute(ctx, sess)
		}

		if !opts.JSONMode && spinner != nil {
			spinner.Stop()
		}

		if ctx.Err() != nil {
			if rbErr := revertBackups(ws.Root, sessDir); rbErr != nil && !opts.JSONMode {
				fmt.Printf("%s Warning: rollback incomplete: %v\n", styleWarn, rbErr)
			}
			return ctx.Err()
		}

		if err != nil {
			return fmt.Errorf("orchestrator: run_build_command: %w", err)
		}

		bs, _ := LoadBuild(sessDir)
		durationSec := 0.0
		if bs != nil {
			durationSec = float64(bs.DurationMs) / 1000.0
		}

		if buildResult.Success {
			buildSuccess = true
			planner.Completed = append(planner.Completed, "run_build_command")
			_ = SavePlanner(sessDir, planner)

			// Clean up backups on success
			os.RemoveAll(filepath.Join(sessDir, "backups"))

			retry := planner.Retries["fix_and_rebuild"]
			if anyPatchApplied {
				diffArgs := []string{"diff", "--color=always"}
				if opts.JSONMode {
					diffArgs = []string{"diff"}
				}
				diffCmd := tools.RunCommand{
					Command: "git",
					Args:    diffArgs,
					Dir:     ws.Root,
				}
				diffRes, diffErr := diffCmd.Execute(ctx, sess)

				diffOutput := ""
				if diffErr == nil {
					diffOutput = diffRes.Output
				}
				if createdFiles, cfErr := tools.LoadCreatedFiles(sessDir); cfErr == nil && len(createdFiles) > 0 {
					if createdDiff := buildCreatedFilesDiff(ws.Root, createdFiles); createdDiff != "" {
						if diffOutput != "" && !strings.HasSuffix(diffOutput, "\n") {
							diffOutput += "\n"
						}
						diffOutput += createdDiff
					}
				}

				if !opts.JSONMode {
					fmt.Printf("%s Build succeeded after %d fix attempt(s) (%.1fs)\n\n", cliutil.IconSuccess, retry.Count, durationSec)

					// Show colorized diff of what was fixed (including AI-created files)
					if diffOutput != "" {
						fmt.Println(diffOutput)
					}
				}

				if (opts.NonInteractive || opts.JSONMode) && opts.Action.IsDeploy() {
					isRender := strings.EqualFold(providerName, "render")
					if !opts.DeployPatched || isRender {
						if opts.JSONMode && diffOutput != "" {
							fmt.Fprintln(os.Stderr, diffOutput)
						}
						if isRender {
							return fmt.Errorf("build succeeded with uncommitted AI fixes; render builds the pushed remote commit, so commit and push them before deploying")
						}
						return fmt.Errorf("build succeeded with uncommitted AI fixes; commit them or pass --deploy-patched to deploy")
					}
				}

				if opts.IsInteractive && !opts.JSONMode {
					if CheckCommitApproval(os.Stdin, os.Stdout) {
						// Commit the changes
						fmt.Printf("%s Committing fixes...\n", styleArrow)
						commitCmd := tools.RunCommand{
							Command: "git",
							Args:    []string{"commit", "-am", "chore: auto-fix build errors"},
							Dir:     ws.Root,
						}
						commitCmd.Execute(ctx, sess)

						// Push the changes
						fmt.Printf("%s Pushing fixes to remote...\n", styleArrow)
						pushCmd := tools.RunCommand{
							Command: "git",
							Args:    []string{"push"},
							Dir:     ws.Root,
						}
						pushCmd.Execute(ctx, sess)
						fmt.Printf("%s Fixes committed and pushed successfully!\n\n", styleCheck)

						// Re-run git validation to update project.json with the NEW commit SHA
						// so that the deploy provider deploys the fixed code instead of the old broken commit.
						gitVal := tools.GitValidate{
							WorkspaceRoot: ws.Root,
							GitRoot:       ws.GitRoot,
							SessionDir:    sessDir,
							Provider:      providerName,
						}
						gitVal.Execute(ctx, sess)
					} else {
						if providerName == "render" {
							fmt.Printf("%s Warning: You chose not to push the fixes. Remote providers like Render will deploy the old broken commit.\n\n", styleWarn)
						} else {
							fmt.Printf("%s Warning: You chose not to commit the fixes. They will remain in your working directory.\n\n", styleWarn)
						}
					}
				}
			} else if !opts.JSONMode {
				fmt.Printf("%s Build succeeded (%.1fs) → %s\n\n", styleCheck, durationSec, buildResult.Output)
			}
			break
		}

		retry := planner.Retries["fix_and_rebuild"]
		retry.Count++
		planner.Retries["fix_and_rebuild"] = retry
		planner.Failed = append(planner.Failed, "run_build_command")

		errorMsg := buildResult.Error
		if bs != nil && bs.LogPath != "" {
			if tail, tailErr := tools.ReadTailLines(bs.LogPath, 20); tailErr == nil && tail != "" {
				errorMsg = tail
			}
		}

		// Deterministic Auto-Fix: If it's just missing dependencies, bypass the LLM and fix natively (at most once)
		if !deterministicInstallAttempted && framework == "go" && (strings.Contains(errorMsg, "missing go.sum entry") || strings.Contains(errorMsg, "no required module provides package")) {
			deterministicInstallAttempted = true
			var tidyStart time.Time
			var tidySpinner *cliutil.Spinner
			if !opts.JSONMode {
				tidyStart = time.Now()
				tidySpinner = cliutil.StartSpinner("Missing dependencies detected — running 'go mod tidy'...")
			}
			tidyCmd := tools.RunCommand{Command: "go", Args: []string{"mod", "tidy"}, Dir: ws.Root}
			tidyRes, _ := tidyCmd.Execute(ctx, sess)
			if tidySpinner != nil {
				tidySpinner.Stop()
			}
			if tidyRes.Success {
				if !opts.JSONMode {
					fmt.Printf("%s Dependencies resolved (go mod tidy, %.1fs). Rebuilding...\n", styleCheck, time.Since(tidyStart).Seconds())
				}
				continue
			}
			if !opts.JSONMode {
				fmt.Printf("%s Could not resolve dependencies with 'go mod tidy' (%.1fs)\n", styleCross, time.Since(tidyStart).Seconds())
			}
		}

		if !deterministicInstallAttempted && packageManager != "" && (strings.Contains(errorMsg, "Cannot find module") ||
			strings.Contains(errorMsg, "npm ERR! missing script") ||
			strings.Contains(errorMsg, "is not recognized as an internal or external command") ||
			strings.Contains(errorMsg, "command not found") ||
			strings.Contains(errorMsg, "ELIFECYCLE") ||
			strings.Contains(errorMsg, "vite: not found")) {
			deterministicInstallAttempted = true
			var installStart time.Time
			var installSpinner *cliutil.Spinner
			if !opts.JSONMode {
				installStart = time.Now()
				installSpinner = cliutil.StartSpinner(fmt.Sprintf("Missing dependencies detected — running '%s install'...", packageManager))
			}
			installCmd := tools.RunCommand{Command: packageManager, Args: []string{"install"}, Dir: ws.Root}
			installRes, _ := installCmd.Execute(ctx, sess)
			if installSpinner != nil {
				installSpinner.Stop()
			}
			if installRes.Success {
				if !opts.JSONMode {
					fmt.Printf("%s Dependencies resolved (%s install, %.1fs). Rebuilding...\n", styleCheck, packageManager, time.Since(installStart).Seconds())
				}
				continue
			}
			if !opts.JSONMode {
				fmt.Printf("%s Could not resolve dependencies with '%s install' (%.1fs)\n", styleCross, packageManager, time.Since(installStart).Seconds())
			}
		}

		currentSig := NormalizeErrorSignature(errorMsg)

		if patchApplied && currentSig != "" && currentSig == prevBuildErrorSig {
			stuckCount++
			if !opts.JSONMode {
				fmt.Printf("%s Build error unchanged after patch (stuck loop detected). Reverting and escalating...\n", styleWarn)
			}
			if rbErr := revertBackups(ws.Root, sessDir); rbErr != nil && !opts.JSONMode {
				fmt.Printf("%s Warning: rollback incomplete: %v\n", styleWarn, rbErr)
			}
			planner.CurrentStep = "escalated"
			_ = SavePlanner(sessDir, planner)
			return fmt.Errorf("build error unchanged after patch (stuck loop detected). reverted using file snapshots")
		}

		if currentSig != prevBuildErrorSig {
			prevBuildErrorSig = currentSig
			stuckCount = 0
			if retry.Count > 1 && totalBuildAttempts < maxTotalBuildAttempts {
				retry.Count = 1
				planner.Retries["fix_and_rebuild"] = retry
			}
		}
		patchApplied = false

		step := "run_build_command"
		now := time.Now().UTC()
		planner.Error = ErrorInfo{Step: &step, Message: &errorMsg, OccurredAt: &now}
		_ = SavePlanner(sessDir, planner)

		if !opts.JSONMode {
			fmt.Printf("%s Build failed (attempt %d/%d, %.1fs) → %s\n", styleCross, retry.Count, retry.Max, durationSec, buildResult.Output)
		}

		if llmModel == nil {
			if rbErr := revertBackups(ws.Root, sessDir); rbErr != nil && !opts.JSONMode {
				fmt.Printf("%s Warning: rollback incomplete: %v\n", styleWarn, rbErr)
			}
			planner.CurrentStep = "failed"
			_ = SavePlanner(sessDir, planner)
			return fmt.Errorf("build failed and no LLM model/API key is configured for automatic fixes (pass --model <provider> or run 'atlas models set <provider>')")
		}

		if commitSHA == nil {
			if !opts.JSONMode {
				fmt.Printf("%s No git repository detected. Skipping automatic fix to avoid unsafe writes.\n", styleWarn)
			}
			break
		}

		if retry.Count >= retry.Max {
			if !opts.JSONMode {
				fmt.Printf("%s Exhausted retries. Escalating and reverting changes...\n", styleArrow)
			}
			if rbErr := revertBackups(ws.Root, sessDir); rbErr != nil && !opts.JSONMode {
				fmt.Printf("%s Warning: rollback incomplete: %v\n", styleWarn, rbErr)
			}
			planner.CurrentStep = "escalated"
			_ = SavePlanner(sessDir, planner)
			return fmt.Errorf("build failed and exhausted fix attempts. reverted using file snapshots")
		}

		if totalBuildAttempts >= maxTotalBuildAttempts {
			if !opts.JSONMode {
				fmt.Printf("%s Exhausted total build limit (%d attempts). Escalating and reverting changes...\n", styleArrow, maxTotalBuildAttempts)
			}
			if rbErr := revertBackups(ws.Root, sessDir); rbErr != nil && !opts.JSONMode {
				fmt.Printf("%s Warning: rollback incomplete: %v\n", styleWarn, rbErr)
			}
			planner.CurrentStep = "escalated"
			_ = SavePlanner(sessDir, planner)
			return fmt.Errorf("build failed and reached maximum total build attempts (%d)", maxTotalBuildAttempts)
		}

		// Keep calling the LLM for fixes as long as we haven't burned the hard LLM ceiling.
		// Patch failures (old_str not found) do NOT consume a build retry — only actual
		// failed builds count toward retry.Max. The LLM ceiling (maxLLMFixes) is the
		// safety valve against infinite LLM loops.
		llmFixAttempts := 0
		for llmFixAttempts < maxLLMFixes && totalLLMFixes < maxTotalLLMFixes {
			planner.CurrentStep = "fix_code"
			_ = SavePlanner(sessDir, planner)

			fixProviderName := providerName
			if opts.AgentOverride != "" {
				fixProviderName = "cli:" + strings.ToLower(strings.TrimSpace(opts.AgentOverride))
			}

			modelLabel := fixProviderName
			if llmModel != nil && llmModel.ModelID() != "" {
				modelLabel = llmModel.ModelID()
			}

			var fixStart time.Time
			var fixSpinner *cliutil.Spinner
			if !opts.JSONMode {
				fixStart = time.Now()
				fixSpinner = cliutil.StartSpinner(fmt.Sprintf("Preparing fix with %s...", modelLabel))
			}

			fixTool := tools.FixCode{
				WorkspaceRoot:    ws.Root,
				Model:            llmModel,
				ProviderName:     fixProviderName,
				SessionDir:       sessDir,
				LastPatchError:   lastPatchError,
				ForceIncludeFile: forceIncludeFile,
				OnStatus: func(msg string) {
					if fixSpinner != nil {
						fixSpinner.UpdateMessage(msg)
					}
				},
			}
			fixRes, err := fixTool.Execute(ctx, sess)
			if fixSpinner != nil {
				fixSpinner.Stop()
			}
			if err != nil {
				return fmt.Errorf("orchestrator: fix_code: %w", err)
			}
			llmFixAttempts++
			totalLLMFixes++
			planner.AddUsage(fixRes.TokenUsage)

			if fixRes.Success {
				// Patch applied — record the file and break to rebuild
				forceIncludeFile = fixRes.TargetFile
				lastPatchError = ""
				patchApplied = true
				anyPatchApplied = true
				if !opts.JSONMode {
					fmt.Printf("%s Fix applied by %s (%.1fs)\n", styleCheck, modelLabel, time.Since(fixStart).Seconds())
					fmt.Printf("  %s\n\n", fixRes.Output)
				}
				planner.Completed = append(planner.Completed, "fix_code")
				_ = SavePlanner(sessDir, planner)
				break
			}

			if fixRes.RecoveryRequired {
				if !opts.JSONMode {
					fmt.Printf("  %s Incomplete rollback — stopping automatic repairs: %s\n\n", styleCross, fixRes.Error)
				}
				planner.CurrentStep = "recovery_required"
				_ = SavePlanner(sessDir, planner)
				return fmt.Errorf("build repair halted because rollback was incomplete (backups preserved): %s", fixRes.Error)
			}

			// Any fix failure (patch error, LLM error, missing JSON, etc.)
			// should retry the LLM without moving the build-attempt counter
			// since the codebase was not modified.
			lastPatchError = fixRes.Error
			if strings.Contains(fixRes.Error, "LLM did not return a file to modify") || strings.Contains(fixRes.Error, "model declined to propose a fix") {
				if !opts.JSONMode {
					fmt.Printf("  %s Model declined to propose a fix: %s\n\n", styleWarn, fixRes.Error)
				}
				if rbErr := revertBackups(ws.Root, sessDir); rbErr != nil && !opts.JSONMode {
					fmt.Printf("%s Warning: rollback incomplete: %v\n", styleWarn, rbErr)
				}
				planner.CurrentStep = "escalated"
				_ = SavePlanner(sessDir, planner)
				return fmt.Errorf("build failed and %s", fixRes.Error)
			}
			if fixRes.TargetFile != "" {
				forceIncludeFile = fixRes.TargetFile
			}
			if !opts.JSONMode {
				fmt.Printf("  Fix attempt failed (retrying LLM): %s\n\n", fixRes.Error)
			}
			continue
		}

		if (llmFixAttempts >= maxLLMFixes || totalLLMFixes >= maxTotalLLMFixes) && !patchApplied {
			if !opts.JSONMode {
				fmt.Printf("%s Fix attempts exhausted without applying a valid patch. Escalating and reverting...\n", styleWarn)
			}
			if rbErr := revertBackups(ws.Root, sessDir); rbErr != nil && !opts.JSONMode {
				fmt.Printf("%s Warning: rollback incomplete: %v\n", styleWarn, rbErr)
			}
			planner.CurrentStep = "escalated"
			_ = SavePlanner(sessDir, planner)
			return fmt.Errorf("build failed and exhausted fix attempts. reverted using file snapshots")
		}

		if !opts.JSONMode {
			fmt.Printf("%s Rebuilding with applied fix...\n", styleArrow)
		}
	} // end outer for loop

	if !buildSuccess {
		return fmt.Errorf("action %q aborted due to build failure", opts.Action)
	}
	return nil
}

func executeTests(
	ctx context.Context, ws *workspace.Workspace, sess *session.Session,
	sessDir string, planner *PlannerState, framework, packageManager string, opts RunOptions,
) error {
	planner.CurrentStep = "run_tests"
	_ = SavePlanner(sessDir, planner)

	if !opts.JSONMode {
		fmt.Printf("%s Running tests...\n", styleArrow)
	}
	testTool := tools.RunTests{
		WorkspaceRoot:   ws.Root,
		Framework:       framework,
		PackageManager:  packageManager,
		CommandOverride: opts.TestCommand,
		SessionDir:      sessDir,
	}
	testResult, testErr := testTool.Execute(ctx, sess)
	if testErr != nil {
		return fmt.Errorf("orchestrator: run_tests: %w", testErr)
	}

	var ts struct {
		DurationMs int64 `json:"duration_ms"`
	}
	_ = state.LoadJSON(sessDir, "test.json", &ts)
	durationSec := float64(ts.DurationMs) / 1000.0

	if testResult.Success {
		if !opts.JSONMode {
			fmt.Printf("%s Tests passed (%.1fs) → %s\n\n", styleCheck, durationSec, testResult.Output)
		}
		planner.Completed = append(planner.Completed, "run_tests")
		_ = SavePlanner(sessDir, planner)
	} else {
		if !opts.JSONMode {
			fmt.Printf("%s Tests failed (%.1fs) → %s\n", styleCross, durationSec, testResult.Output)
		}
		planner.Failed = append(planner.Failed, "run_tests")
		_ = SavePlanner(sessDir, planner)
		return fmt.Errorf("action %q aborted due to test failure", opts.Action)
	}
	return nil
}

func executeDeploy(
	ctx context.Context, ws *workspace.Workspace, sessDir string, planner *PlannerState,
	cfg *config.Config, dep *DeploymentState, provider deploy.Provider, providerName string, opts RunOptions,
) error {
	store, _ := credentials.Open()
	var token string
	token = os.Getenv(strings.ToUpper(providerName) + "_TOKEN")
	if token == "" && store != nil {
		if meta, ok, _ := store.GetMeta(providerName); ok && meta.Method == credentials.MethodStoredToken {
			token, _ = store.GetSecret(providerName)
		}
	}

	report, auditErr := audit.AuditWorkspaceForEnv(ws.Root, dep.Environment, providerName, nil)
	if auditErr == nil && provider != nil {
		if lister, ok := provider.(deploy.EnvKeyLister); ok {
			remoteKeys, listErr := lister.ListEnvKeys(ctx, deploy.DeployInput{
				WorkspaceRoot: ws.Root,
				SessionDir:    sessDir,
				Environment:   dep.Environment,
				Token:         token,
			})
			if listErr != nil {
				fmt.Fprintf(os.Stderr, "warning: could not fetch remote env keys from %s: %v\n", providerName, listErr)
			} else {
				audit.MergeRemoteEnvKeys(report, remoteKeys)
			}
		}
	}
	if auditErr != nil {
		if opts.StrictEnv {
			return fmt.Errorf("pre-flight secret audit failed: %w", auditErr)
		}
		if !opts.JSONMode {
			fmt.Printf("%s Pre-flight secret audit skipped: %v\n", styleWarn, auditErr)
		}
	}
	if auditErr == nil && report.MissingCount > 0 {
		if !opts.JSONMode {
			fmt.Printf("\n%s Pre-flight secret audit found %d missing environment variable(s):\n", styleWarn, report.MissingCount)
			count := 0
			for _, s := range report.Secrets {
				if s.Status == audit.StatusMissing {
					fmt.Printf("   %s %s (from %s)\n", styleCross, cliutil.StyleHighlight.Render(s.Key), cliutil.StyleMuted.Render(s.Source))
					count++
					if count >= 10 {
						break
					}
				}
			}
			if report.MissingCount > 10 {
				fmt.Printf("   ... and %d more\n", report.MissingCount-10)
			}
			fmt.Println()
		}

		if opts.StrictEnv {
			return fmt.Errorf("pre-flight secret audit failed: %d missing environment variable(s) and --strict-env is set", report.MissingCount)
		}

		if opts.IsInteractive && !opts.JSONMode {
			proceed, _ := cliutil.PromptConfirm("Some environment variables required by your application were not found locally (if configured in your remote deploy provider dashboard, you can safely continue). Deploy anyway?")
			if !proceed {
				return fmt.Errorf("deployment aborted: missing required environment variables")
			}
		}
	}

	var approved bool
	if opts.NonInteractive || opts.JSONMode {
		AutoApprove(dep, "non-interactive")
		approved = true
	} else {
		approved = CheckApproval(cfg, dep, os.Stdin, os.Stdout)
	}
	if !approved {
		if !opts.JSONMode {
			fmt.Println("\nDeployment cancelled by user.")
		}
		return nil
	}

	if !opts.JSONMode {
		fmt.Printf("%s Deploying to %s (%s)...\n", styleArrow, providerName, dep.Environment)
	}
	planner.CurrentStep = "deploy"
	_ = SavePlanner(sessDir, planner)

	if ws.GitRoot != "" {
		gitRes, gitErr := tools.GitValidate{
			WorkspaceRoot: ws.Root,
			GitRoot:       ws.GitRoot,
			SessionDir:    sessDir,
			Provider:      providerName,
		}.Execute(ctx, nil)
		if gitErr != nil {
			planner.Failed = append(planner.Failed, "deploy")
			_ = SavePlanner(sessDir, planner)
			return fmt.Errorf("git validation before deploy failed: %w", gitErr)
		}
		if !gitRes.Success {
			planner.Failed = append(planner.Failed, "deploy")
			_ = SavePlanner(sessDir, planner)
			return fmt.Errorf("git validation before deploy failed: %s", gitRes.Error)
		}
	}

	progressOut := io.Writer(os.Stdout)
	if opts.JSONMode {
		progressOut = os.Stderr
	}
	deployInput := deploy.DeployInput{
		WorkspaceRoot:  ws.Root,
		SessionDir:     sessDir,
		Environment:    dep.Environment,
		Token:          token,
		ProgressWriter: progressOut,
	}

	isProd := strings.EqualFold(dep.Environment, "production") || dep.Environment == ""
	deployRes, err := provider.Deploy(ctx, deployInput)
	if err != nil {
		if !isProd && deployRes != nil {
			if saveErr := SaveLastPreview(filepath.Join(ws.Root, ".atlas"), providerName, deployRes); saveErr != nil {
				fmt.Fprintf(os.Stderr, "warning: failed to persist last preview deployment: %v\n", saveErr)
			}
		}
		planner.Failed = append(planner.Failed, "deploy")
		_ = SavePlanner(sessDir, planner)
		return fmt.Errorf("deployment failed: %w", err)
	}

	RecordDeployment(dep, deployRes.URL)
	_ = SaveDeployment(sessDir, dep)

	if !isProd {
		if saveErr := SaveLastPreview(filepath.Join(ws.Root, ".atlas"), providerName, deployRes); saveErr != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to persist last preview deployment: %v\n", saveErr)
		}
	}

	if !opts.JSONMode {
		fmt.Printf("\n%s\n\n", cliutil.FormatBox(fmt.Sprintf("%s Deployed successfully to %s", cliutil.IconSuccess, cliutil.StyleHighlight.Render(deployRes.URL))))
		fmt.Printf("%s Running post-deployment health check...\n", styleArrow)
	}
	if isProd && dep.LastHealthyDeployment == nil {
		if prevHealthy, err := LoadLastHealthy(filepath.Join(ws.Root, ".atlas"), providerName); err == nil && prevHealthy != nil {
			usePrev := true
			if providerName == "netlify" && prevHealthy.SiteID != "" {
				if proj, pErr := LoadProject(sessDir); pErr == nil && proj != nil && proj.NetlifySiteID != nil && *proj.NetlifySiteID != "" && prevHealthy.SiteID != *proj.NetlifySiteID {
					usePrev = false
				}
			}
			if usePrev {
				dep.LastHealthyDeployment = prevHealthy
			}
		}
	}
	healthErr := runHealthCheck(ctx, provider, deployRes, opts.HealthCheck)

	commitSHA := ""
	if proj, pErr := LoadProject(sessDir); pErr == nil && proj != nil && proj.Git.CommitSHA != nil {
		commitSHA = *proj.Git.CommitSHA
	}
	if histErr := AppendHistory(filepath.Join(ws.Root, ".atlas"), HistoryEntry{
		SessionID:   filepath.Base(sessDir),
		Provider:    providerName,
		Environment: dep.Environment,
		CommitSHA:   commitSHA,
		URL:         deployRes.URL,
		ProviderRef: deployRes.ProviderRef,
		SiteID:      deployRes.SiteID,
		ServiceID:   deployRes.ServiceID,
		ProjectID:   deployRes.ProjectID,
		Healthy:     healthErr == nil,
		DeployedAt:  deployRes.DeployedAt,
	}); histErr != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to persist deployment history: %v\n", histErr)
	}

	if healthErr == nil {
		if !opts.JSONMode {
			fmt.Printf("%s Health check passed!\n", styleCheck)
		}
		if isProd {
			dep.LastHealthyDeployment = deployRes
			_ = SaveDeployment(sessDir, dep)
			if saveErr := SaveLastHealthy(filepath.Join(ws.Root, ".atlas"), providerName, deployRes); saveErr != nil {
				fmt.Fprintf(os.Stderr, "warning: failed to persist last healthy deployment: %v\n", saveErr)
			}
		}
	} else {
		if !opts.JSONMode {
			fmt.Printf("%s Health check failed: %v\n", styleCross, healthErr)
		}

		if !isProd {
			planner.Failed = append(planner.Failed, "deploy")
			_ = SavePlanner(sessDir, planner)
			return fmt.Errorf("preview deployment health check failed: %v", healthErr)
		}

		if dep.LastHealthyDeployment == nil {
			planner.Failed = append(planner.Failed, "deploy")
			_ = SavePlanner(sessDir, planner)
			return fmt.Errorf("health check failed and no prior healthy deployment exists to rollback to")
		}

		doRollback := opts.AutoRollback
		if !doRollback && opts.IsInteractive && !opts.JSONMode {
			// Prompt for rollback
			fmt.Printf("\n%s A previous healthy deployment exists. Do you want to rollback to %s? [y/N]: ", styleWarn, dep.LastHealthyDeployment.URL)
			var resp string
			fmt.Scanln(&resp)
			if strings.ToLower(strings.TrimSpace(resp)) == "y" {
				doRollback = true
			}
		}

		if doRollback {
			if !opts.JSONMode {
				fmt.Printf("%s Rolling back to previous healthy deployment...\n", styleArrow)
			}
			rbErr := provider.Rollback(ctx, dep.LastHealthyDeployment, deployInput)
			if rbErr != nil {
				return fmt.Errorf("rollback failed: %w", rbErr)
			}

			if !opts.JSONMode {
				fmt.Printf("%s Rollback executed. Verifying health...\n", styleArrow)
			}
			rbHealthErr := runHealthCheck(ctx, provider, dep.LastHealthyDeployment, opts.HealthCheck)
			if rbHealthErr != nil {
				return fmt.Errorf("rolled back deployment failed health check: %w", rbHealthErr)
			}

			if !opts.JSONMode {
				fmt.Printf("%s Successfully rolled back to %s\n", styleCheck, dep.LastHealthyDeployment.URL)
			}

			RecordDeployment(dep, dep.LastHealthyDeployment.URL)
			_ = SaveDeployment(sessDir, dep)

			// Leave dep.LastHealthyDeployment as is, because it's still the last healthy one
		} else {
			return fmt.Errorf("deployment is unhealthy and rollback was declined")
		}
	}

	planner.Completed = append(planner.Completed, "deploy")
	planner.CurrentStep = "done"
	_ = SavePlanner(sessDir, planner)

	return nil
}

func runHealthCheck(ctx context.Context, provider deploy.Provider, res *deploy.Deployment, opts deploy.HealthCheckOptions) error {
	if opts.Path != "" || len(opts.ExpectedStatuses) > 0 || opts.Timeout > 0 {
		return deploy.HTTPHealthCheckWithOptions(ctx, res.URL, opts)
	}
	return provider.HealthCheck(ctx, res)
}
