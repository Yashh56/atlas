package vercel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/credentials"
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/state"
	"github.com/Yashh56/atlas/internal/tools"
)

var execCommandContext = exec.CommandContext

// VercelProvider implements Provider for Vercel.
type VercelProvider struct{}

func (v *VercelProvider) Name() string { return "vercel" }

func buildDeployArgs(in deploy.DeployInput) []string {
	args := []string{"deploy"}
	if !strings.EqualFold(in.Environment, "preview") {
		args = append(args, "--prod")
	}
	args = append(args, "--yes", "--cwd", in.WorkspaceRoot)
	if in.Token != "" {
		args = append(args, "--token", in.Token)
	}
	return args
}

func (v *VercelProvider) Deploy(ctx context.Context, in deploy.DeployInput) (*deploy.Deployment, error) {
	// If a token is provided in the input, we use it. Otherwise, we rely on the Vercel CLI's internal session.
	args := buildDeployArgs(in)

	// We reuse tools.RunCommand to execute the CLI.
	// We don't need a session here since we just want to run a simple command and get output.
	cmdTool := tools.RunCommand{
		Command: "vercel",
		Args:    args,
		Dir:     in.WorkspaceRoot,
	}

	res, err := cmdTool.Execute(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("vercel deploy failed to execute: %w", err)
	}

	if !res.Success {
		return nil, fmt.Errorf("vercel deploy failed (code: %s):\n%s", res.Error, res.Output)
	}

	url, err := parseVercelURL(res.Output)
	if err != nil {
		return nil, fmt.Errorf("failed to parse deployment URL from output: %w", err)
	}

	return &deploy.Deployment{
		URL:         url,
		Provider:    "vercel",
		ProviderRef: url,
		DeployedAt:  time.Now().UTC(),
	}, nil
}

func (v *VercelProvider) HealthCheck(ctx context.Context, d *deploy.Deployment) error {
	return deploy.HTTPHealthCheck(ctx, d.URL, 200)
}

func (v *VercelProvider) Rollback(ctx context.Context, to *deploy.Deployment, in deploy.DeployInput) error {
	args := []string{"rollback", to.ProviderRef, "--yes"}
	if in.Token != "" {
		args = append(args, "--token", in.Token)
	}

	cmdTool := tools.RunCommand{
		Command: "vercel",
		Args:    args,
		Dir:     in.WorkspaceRoot,
	}

	rollbackCtx, cancel := context.WithTimeout(ctx, 3*time.Minute+15*time.Second)
	defer cancel()

	res, err := cmdTool.Execute(rollbackCtx, nil)
	if err != nil {
		return fmt.Errorf("vercel rollback execution failed: %w", err)
	}
	if !res.Success {
		return fmt.Errorf("vercel rollback failed: %s\nOutput:\n%s", res.Error, res.Output)
	}
	return nil
}

func buildDeletePreviewArgs(d *deploy.Deployment, in deploy.DeployInput) ([]string, error) {
	var target string
	if d != nil {
		target = d.ProviderRef
		if target == "" {
			target = d.URL
		}
	}
	if target == "" {
		return nil, fmt.Errorf("vercel preview delete: missing deployment URL or ID")
	}
	args := []string{"remove", target, "--safe", "--yes"}
	if in.Token != "" {
		args = append(args, "--token", in.Token)
	}
	return args, nil
}

func (v *VercelProvider) DeletePreview(ctx context.Context, d *deploy.Deployment, in deploy.DeployInput) error {
	args, err := buildDeletePreviewArgs(d, in)
	if err != nil {
		return err
	}

	cmdTool := tools.RunCommand{
		Command: "vercel",
		Args:    args,
		Dir:     in.WorkspaceRoot,
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	res, err := cmdTool.Execute(lookupCtx, nil)
	if err != nil {
		return fmt.Errorf("vercel preview delete execution failed: %w", err)
	}
	if !res.Success {
		return fmt.Errorf("vercel preview delete failed: %s\nOutput:\n%s", res.Error, res.Output)
	}
	return nil
}

var vercelEnvKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var vercelURLRe = regexp.MustCompile(`https://[a-zA-Z0-9\-\.]+\.vercel\.app`)

func vercelEnvTarget(env string) string {
	if strings.EqualFold(strings.TrimSpace(env), "preview") {
		return "preview"
	}
	return "production"
}

func resolveVercelPreviewBranch(in deploy.DeployInput) string {
	if in.SessionDir != "" {
		var proj struct {
			Git struct {
				Branch string `json:"branch"`
			} `json:"git"`
		}
		if err := state.LoadJSON(in.SessionDir, "project.json", &proj); err == nil {
			branch := strings.TrimSpace(proj.Git.Branch)
			if branch != "" && branch != "HEAD" {
				return branch
			}
		}
	}
	for _, envKey := range []string{"GITHUB_HEAD_REF", "GITHUB_REF_NAME"} {
		branch := strings.TrimSpace(os.Getenv(envKey))
		if branch != "" && branch != "HEAD" {
			return branch
		}
	}
	if in.WorkspaceRoot != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		cmdTool := tools.RunCommand{
			Command: "git",
			Args:    []string{"symbolic-ref", "--short", "-q", "HEAD"},
			Dir:     in.WorkspaceRoot,
		}
		if res, err := cmdTool.Execute(ctx, nil); err == nil && res.Success {
			branch := strings.TrimSpace(res.Output)
			if branch != "" && branch != "HEAD" {
				return branch
			}
		}
	}
	return ""
}

func buildListEnvKeysArgs(in deploy.DeployInput) []string {
	target := vercelEnvTarget(in.Environment)
	args := []string{"env", "list", target}
	if target == "preview" {
		if branch := resolveVercelPreviewBranch(in); branch != "" {
			args = append(args, branch)
		}
	}
	args = append(args, "--cwd", in.WorkspaceRoot)
	if in.Token != "" {
		args = append(args, "--token", in.Token)
	}
	return args
}

func parseVercelEnvKeys(output string) []string {
	seen := make(map[string]struct{})

	trimmed := strings.TrimSpace(output)
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
			for k := range obj {
				if vercelEnvKeyRe.MatchString(k) {
					seen[k] = struct{}{}
				}
			}
		}
	}

	if len(seen) == 0 {
		for _, line := range strings.Split(output, "\n") {
			trimmedLine := strings.TrimSpace(line)
			if trimmedLine == "" || strings.HasPrefix(trimmedLine, "Vercel CLI") {
				continue
			}
			fields := strings.Fields(trimmedLine)
			if len(fields) == 0 {
				continue
			}
			key := fields[0]
			if strings.EqualFold(key, "name") && len(fields) >= 2 && strings.EqualFold(fields[1], "value") {
				continue
			}
			if vercelEnvKeyRe.MatchString(key) {
				seen[key] = struct{}{}
			}
		}
	}

	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (v *VercelProvider) ListEnvKeys(ctx context.Context, in deploy.DeployInput) ([]string, error) {
	args := buildListEnvKeysArgs(in)
	cmdTool := tools.RunCommand{
		Command: "vercel",
		Args:    args,
		Dir:     in.WorkspaceRoot,
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	res, err := cmdTool.Execute(lookupCtx, nil)
	if err != nil {
		return nil, fmt.Errorf("vercel env list execution failed: %w", err)
	}
	if !res.Success {
		// Never include raw CLI output in error messages because it may contain secrets.
		return nil, fmt.Errorf("vercel env list failed: %s", res.Error)
	}
	return parseVercelEnvKeys(res.Output), nil
}

func buildPromoteArgs(d *deploy.Deployment, in deploy.DeployInput) ([]string, error) {
	var target string
	if d != nil {
		target = d.ProviderRef
		if target == "" {
			target = d.URL
		}
	}
	if target == "" {
		return nil, fmt.Errorf("vercel promote: missing deployment URL or ID")
	}
	args := []string{"promote", target, "--yes", "--timeout", "3m", "--cwd", in.WorkspaceRoot}
	if in.Token != "" {
		args = append(args, "--token", in.Token)
	}
	return args, nil
}

func (v *VercelProvider) Promote(ctx context.Context, d *deploy.Deployment, in deploy.DeployInput) (*deploy.Deployment, error) {
	args, err := buildPromoteArgs(d, in)
	if err != nil {
		return nil, err
	}

	target := d.ProviderRef
	if target == "" {
		target = d.URL
	}

	cmdTool := tools.RunCommand{
		Command: "vercel",
		Args:    args,
		Dir:     in.WorkspaceRoot,
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Minute+15*time.Second)
	defer cancel()

	res, err := cmdTool.Execute(lookupCtx, nil)
	if err != nil {
		return nil, fmt.Errorf("vercel promote execution failed: %w", err)
	}
	if !res.Success {
		return nil, fmt.Errorf("vercel promote failed: %s\nOutput:\n%s", res.Error, res.Output)
	}

	url, parseErr := parseVercelURL(res.Output)
	if parseErr != nil || url == "" {
		url = d.URL
	}
	return &deploy.Deployment{
		URL:         url,
		Provider:    "vercel",
		ProviderRef: target,
		Environment: "production",
		DeployedAt:  time.Now().UTC(),
	}, nil
}

func readLinkedVercelProject(workspaceRoot string) (project string, orgID string, err error) {
	projectFile := filepath.Join(workspaceRoot, ".vercel", "project.json")
	data, err := os.ReadFile(projectFile)
	if err != nil {
		return "", "", fmt.Errorf("vercel project is not linked in %s (missing .vercel/project.json); run 'vercel link --cwd %s' first", workspaceRoot, workspaceRoot)
	}
	var cfg struct {
		ProjectName string `json:"projectName"`
		ProjectID   string `json:"projectId"`
		OrgID       string `json:"orgId"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return "", "", fmt.Errorf("failed to parse %s: %w", projectFile, err)
	}
	orgID = strings.TrimSpace(cfg.OrgID)
	if name := strings.TrimSpace(cfg.ProjectName); name != "" {
		return name, orgID, nil
	}
	if id := strings.TrimSpace(cfg.ProjectID); id != "" {
		return id, orgID, nil
	}
	return "", "", fmt.Errorf("missing projectName/projectId in %s; run 'vercel link --cwd %s' to relink", projectFile, workspaceRoot)
}

func buildListPreviewsArgs(in deploy.DeployInput) ([]string, error) {
	projectName, orgID, err := readLinkedVercelProject(in.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	args := []string{"ls", projectName, "--environment", "preview", "--cwd", in.WorkspaceRoot}
	if orgID != "" {
		args = append(args, "--scope", orgID)
	}
	if in.Token != "" {
		args = append(args, "--token", in.Token)
	}
	return args, nil
}

func parseVercelPreviews(output string) []*deploy.Deployment {
	seen := make(map[string]struct{})
	var previews []*deploy.Deployment
	for _, line := range strings.Split(output, "\n") {
		isPreview := false
		for _, field := range strings.Fields(line) {
			if strings.HasPrefix(strings.ToLower(field), "http") {
				continue
			}
			if strings.EqualFold(field, "preview") {
				isPreview = true
				break
			}
		}
		if !isPreview {
			continue
		}
		for _, url := range vercelURLRe.FindAllString(line, -1) {
			if _, ok := seen[url]; ok {
				continue
			}
			seen[url] = struct{}{}
			previews = append(previews, &deploy.Deployment{
				Provider:    "vercel",
				Environment: "preview",
				URL:         url,
				ProviderRef: url,
			})
		}
	}
	return previews
}

func (v *VercelProvider) ListPreviews(ctx context.Context, in deploy.DeployInput) ([]*deploy.Deployment, error) {
	args, err := buildListPreviewsArgs(in)
	if err != nil {
		return nil, err
	}
	cmdTool := tools.RunCommand{
		Command: "vercel",
		Args:    args,
		Dir:     in.WorkspaceRoot,
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	res, err := cmdTool.Execute(lookupCtx, nil)
	if err != nil {
		return nil, fmt.Errorf("vercel ls execution failed: %w", err)
	}
	if !res.Success {
		return nil, fmt.Errorf("vercel ls failed: %s\nOutput:\n%s", res.Error, res.Output)
	}
	return parseVercelPreviews(res.Output), nil
}

// parseVercelURL extracts the deployment URL from the stdout of the vercel CLI.
// It looks for a https://*.vercel.app URL on a line by itself or at the end of the output.
func parseVercelURL(output string) (string, error) {
	// Simple regex to find the vercel app URL in the output.
	re := regexp.MustCompile(`(https://[a-zA-Z0-9\-\.]+\.vercel\.app)`)
	matches := re.FindAllStringSubmatch(output, -1)

	if len(matches) > 0 {
		// Vercel usually prints the prod URL last
		return matches[len(matches)-1][1], nil
	}

	return "", fmt.Errorf("no vercel.app URL found in output")
}

func (p *VercelProvider) Logs(ctx context.Context, d *deploy.Deployment, w io.Writer, follow bool) error {
	token, _ := resolveVercelToken()

	args := []string{"logs", d.URL}
	if token != "" {
		args = append(args, "--token", token)
	}
	if follow {
		args = append(args, "--follow")
	}

	cmdName := "vercel"
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath(cmdName); err == nil {
			ext := strings.ToLower(filepath.Ext(p))
			if ext == ".cmd" || ext == ".bat" {
				args = append([]string{"/d", "/c", p}, args...)
				cmdName = "cmd.exe"
			}
		}
	}

	cmd := execCommandContext(ctx, cmdName, args...)
	cmd.Stdout = w
	cmd.Stderr = w
	return cmd.Run()
}

func resolveVercelToken() (string, error) {
	// A bit hacky, but replicates deploy.EnsureProviderAuth's behavior.
	// Since we don't have store easily, we load it.
	store, _ := credentials.Open()
	token, _ := deploy.EnsureProviderAuth("vercel", "VERCEL_TOKEN", store, io.Discard)
	// Even if token is empty, vercel CLI might be authenticated via ~/.local/share/com.vercel.cli
	return token, nil
}
