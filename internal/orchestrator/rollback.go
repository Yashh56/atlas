package orchestrator

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/cliutil"
	"github.com/Yashh56/atlas/internal/config"
	"github.com/Yashh56/atlas/internal/credentials"
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/deploy/netlify"
	"github.com/Yashh56/atlas/internal/deploy/railway"
	"github.com/Yashh56/atlas/internal/deploy/render"
	"github.com/Yashh56/atlas/internal/deploy/vercel"
	"github.com/Yashh56/atlas/internal/workspace"
)

// RollbackOptions configures a standalone rollback invocation.
type RollbackOptions struct {
	Provider      string
	To            string
	Yes           bool
	IsInteractive bool
	JSONMode      bool
	HealthCheck   deploy.HealthCheckOptions
	Input         io.Reader        // optional, defaults to os.Stdin
	Output        io.Writer        // optional, defaults to os.Stdout
	Registry      *deploy.Registry // optional, for dependency injection in tests
}

// RollbackSummary holds the structured outcome of a standalone rollback.
type RollbackSummary struct {
	Success       bool    `json:"success"`
	Provider      string  `json:"provider,omitempty"`
	DeploymentURL string  `json:"deployment_url,omitempty"`
	ProviderRef   string  `json:"provider_ref,omitempty"`
	DeployedAt    string  `json:"deployed_at,omitempty"`
	DurationSec   float64 `json:"duration_sec"`
	Error         string  `json:"error,omitempty"`
}

// Rollback restores the last recorded healthy deployment for a workspace.
func Rollback(ctx context.Context, workspacePath string, opts RollbackOptions) (summary *RollbackSummary, retErr error) {
	startTime := time.Now()
	in := opts.Input
	if in == nil {
		in = os.Stdin
	}
	out := opts.Output
	if out == nil {
		out = os.Stdout
	}

	summary = &RollbackSummary{}
	defer func() {
		summary.DurationSec = math.Round(time.Since(startTime).Seconds()*100) / 100
		if retErr != nil {
			summary.Success = false
			summary.Error = retErr.Error()
		} else {
			summary.Success = true
		}
		if opts.JSONMode {
			data, _ := json.MarshalIndent(summary, "", "  ")
			fmt.Fprintln(out, string(data))
		}
	}()

	ws, err := workspace.Resolve(workspacePath)
	if err != nil {
		return summary, fmt.Errorf("orchestrator: resolving workspace: %w", err)
	}
	if !ws.Exists {
		return summary, fmt.Errorf("orchestrator: workspace path %q does not exist", workspacePath)
	}

	atlasDir := filepath.Join(ws.Root, ".atlas")

	var providerName string
	var target *deploy.Deployment
	if strings.TrimSpace(opts.To) != "" {
		entries, err := LoadHistory(atlasDir)
		if err != nil {
			return summary, fmt.Errorf("loading deployment history: %w", err)
		}
		entry, err := FindHistoryEntry(entries, opts.To)
		if err != nil {
			return summary, err
		}
		if strings.EqualFold(entry.Environment, "preview") {
			return summary, fmt.Errorf("deployment %q is a preview deployment; use 'atlas promote %s' instead of rollback", opts.To, entry.ID)
		}
		if opts.Provider != "" && !strings.EqualFold(opts.Provider, entry.Provider) {
			return summary, fmt.Errorf("deployment %q belongs to provider %q, not %q", opts.To, entry.Provider, opts.Provider)
		}
		providerName = strings.ToLower(strings.TrimSpace(entry.Provider))
		target = &deploy.Deployment{
			URL:         entry.URL,
			Provider:    providerName,
			ProviderRef: entry.ProviderRef,
			SiteID:      entry.SiteID,
			ServiceID:   entry.ServiceID,
			ProjectID:   entry.ProjectID,
			Environment: entry.Environment,
			DeployedAt:  entry.DeployedAt,
		}
	} else {
		records, err := ListLastHealthy(atlasDir)
		if err != nil {
			return summary, fmt.Errorf("loading last healthy deployments: %w", err)
		}
		if len(records) == 0 {
			return summary, errors.New("no healthy deployments recorded for this workspace")
		}

		if opts.Provider != "" {
			providerName = strings.ToLower(strings.TrimSpace(opts.Provider))
		} else if len(records) == 1 {
			for k := range records {
				providerName = k
			}
		} else {
			providers := make([]string, 0, len(records))
			for k := range records {
				providers = append(providers, k)
			}
			sort.Strings(providers)
			return summary, fmt.Errorf("multiple providers have recorded healthy deployments (%s); please specify --provider", strings.Join(providers, ", "))
		}

		target = records[providerName]
		if target == nil {
			return summary, fmt.Errorf("no healthy deployment recorded for provider %q", providerName)
		}
	}
	summary.Provider = providerName

	summary.DeploymentURL = target.URL
	summary.ProviderRef = target.ProviderRef
	if !target.DeployedAt.IsZero() {
		summary.DeployedAt = target.DeployedAt.UTC().Format(time.RFC3339)
	}

	// Safety confirmation before any provider mutation.
	if !opts.Yes {
		if !opts.IsInteractive || opts.JSONMode {
			return summary, errors.New("rollback requires explicit confirmation: pass --yes to confirm")
		}
		deployedAtStr := "unknown"
		if !target.DeployedAt.IsZero() {
			deployedAtStr = target.DeployedAt.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(out, "\nRollback target:\n")
		fmt.Fprintf(out, "  Provider:    %s\n", providerName)
		fmt.Fprintf(out, "  URL:         %s\n", target.URL)
		fmt.Fprintf(out, "  Ref:         %s\n", target.ProviderRef)
		fmt.Fprintf(out, "  Deployed at: %s\n\n", deployedAtStr)
		fmt.Fprint(out, "Proceed with rollback? [y/N]: ")

		reader := bufio.NewReader(in)
		line, readErr := reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return summary, fmt.Errorf("reading confirmation: %w", readErr)
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		if answer != "y" && answer != "yes" {
			return summary, errors.New("rollback cancelled by user")
		}
	}

	sessDir := atlasDir
	if latestData, err := os.ReadFile(filepath.Join(atlasDir, "sessions", "latest")); err == nil {
		if latestID := strings.TrimSpace(string(latestData)); latestID != "" {
			sessDir = filepath.Join(atlasDir, "sessions", latestID)
		}
	}

	provider, token, err := resolveProviderWithAuth(ctx, ws.Root, providerName, opts.Registry, opts.IsInteractive, opts.JSONMode, in, out)
	if err != nil {
		return summary, err
	}

	if !opts.JSONMode {
		fmt.Fprintf(out, "%s Rolling back %s to %s...\n", styleArrow, providerName, target.URL)
	}

	progressOut := out
	if opts.JSONMode {
		progressOut = io.Discard
	}

	deployInput := deploy.DeployInput{
		WorkspaceRoot:  ws.Root,
		SessionDir:     sessDir,
		Environment:    "production",
		Token:          token,
		ProgressWriter: progressOut,
	}

	if err := provider.Rollback(ctx, target, deployInput); err != nil {
		return summary, fmt.Errorf("rollback failed: %w", err)
	}

	if !opts.JSONMode {
		fmt.Fprintf(out, "%s Rollback executed. Verifying health...\n", styleArrow)
	}

	if err := runHealthCheck(ctx, provider, target, opts.HealthCheck); err != nil {
		return summary, fmt.Errorf("rolled back deployment failed health check: %w", err)
	}

	if saveErr := SaveLastHealthy(atlasDir, providerName, target); saveErr != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to persist last healthy deployment: %v\n", saveErr)
	}

	if !opts.JSONMode {
		fmt.Fprintf(out, "%s Successfully rolled back to %s\n", cliutil.IconSuccess, target.URL)
	}

	return summary, nil
}

func defaultDeployRegistry() *deploy.Registry {
	registry := deploy.NewRegistry()
	registry.Register(&vercel.VercelProvider{})
	registry.Register(&render.RenderProvider{})
	registry.Register(&netlify.NetlifyProvider{})
	registry.Register(&railway.RailwayProvider{})
	return registry
}

func resolveProviderWithAuth(
	ctx context.Context,
	wsRoot string,
	providerName string,
	registry *deploy.Registry,
	isInteractive bool,
	jsonMode bool,
	in io.Reader,
	out io.Writer,
) (deploy.Provider, string, error) {
	var token string

	if registry == nil {
		registry = defaultDeployRegistry()

		store, storeErr := credentials.Open()
		if storeErr != nil && !jsonMode {
			fmt.Fprintf(out, "%s Could not open credential store: %v — continuing without it\n", styleWarn, storeErr)
		}

		envVar := strings.ToUpper(providerName) + "_TOKEN"
		if providerName == "railway" && os.Getenv("RAILWAY_TOKEN") == "" && os.Getenv("RAILWAY_API_TOKEN") != "" {
			envVar = "RAILWAY_API_TOKEN"
		}

		authOut := out
		if jsonMode {
			authOut = io.Discard
		}

		var authErr error
		token, authErr = deploy.EnsureProviderAuth(providerName, envVar, store, authOut)
		if authErr != nil {
			return nil, "", authErr
		}

		if token == "" {
			authIn := in
			if authIn == nil {
				authIn = os.Stdin
			}
			if !isInteractive || jsonMode {
				authIn = strings.NewReader("")
			}
			cfg, _ := config.Load(filepath.Join(wsRoot, ".atlas", "config.json"))
			var runner deploy.CommandRunner = deploy.OSCommandRunner{}
			if !isInteractive || jsonMode {
				runner = nonInteractiveAuthRunner{CommandRunner: runner}
			}
			switch providerName {
			case "vercel":
				if err := vercel.EnsureVercelAuthFull(ctx, store, cfg, runner, authIn, authOut); err != nil {
					return nil, "", fmt.Errorf("Vercel auth failed: %w", err)
				}
			case "render":
				if err := render.EnsureRenderAuthFull(ctx, store, cfg, runner, authIn, authOut); err != nil {
					return nil, "", fmt.Errorf("Render auth failed: %w", err)
				}
			case "netlify":
				if err := netlify.EnsureNetlifyAuthFull(ctx, store, cfg, runner, authIn, authOut); err != nil {
					return nil, "", fmt.Errorf("Netlify auth failed: %w", err)
				}
			case "railway":
				if err := railway.EnsureRailwayAuthFull(ctx, store, cfg, runner, authIn, authOut); err != nil {
					return nil, "", fmt.Errorf("Railway auth failed: %w", err)
				}
			}
			token, _ = deploy.EnsureProviderAuth(providerName, envVar, store, io.Discard)
		}
	}

	provider, ok := registry.Get(providerName)
	if !ok {
		return nil, "", fmt.Errorf("orchestrator: provider %q not supported", providerName)
	}
	return provider, token, nil
}

type nonInteractiveAuthRunner struct {
	deploy.CommandRunner
}

func (r nonInteractiveAuthRunner) RunInteractive(_ context.Context, _ string, name string, args ...string) error {
	return fmt.Errorf("interactive login (%s %s) is disabled in non-interactive/JSON mode; provide a provider token or log in first", name, strings.Join(args, " "))
}
