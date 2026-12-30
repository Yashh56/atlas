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
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/workspace"
)

// PreviewDeleteOptions configures a preview deployment deletion.
type PreviewDeleteOptions struct {
	Provider      string
	Yes           bool
	IsInteractive bool
	JSONMode      bool
	Input         io.Reader        // optional, defaults to os.Stdin
	Output        io.Writer        // optional, defaults to os.Stdout
	Registry      *deploy.Registry // optional, for dependency injection in tests
}

// PreviewDeleteSummary holds the structured outcome of deleting a preview deployment.
type PreviewDeleteSummary struct {
	Success       bool    `json:"success"`
	Provider      string  `json:"provider,omitempty"`
	DeploymentURL string  `json:"deployment_url,omitempty"`
	ProviderRef   string  `json:"provider_ref,omitempty"`
	DeployedAt    string  `json:"deployed_at,omitempty"`
	DurationSec   float64 `json:"duration_sec"`
	Error         string  `json:"error,omitempty"`
}

// DeletePreview deletes the last recorded preview deployment for a workspace.
func DeletePreview(ctx context.Context, workspacePath string, opts PreviewDeleteOptions) (summary *PreviewDeleteSummary, retErr error) {
	startTime := time.Now()
	in := opts.Input
	if in == nil {
		in = os.Stdin
	}
	out := opts.Output
	if out == nil {
		out = os.Stdout
	}

	summary = &PreviewDeleteSummary{}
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
	records, err := ListLastPreview(atlasDir)
	if err != nil {
		return summary, fmt.Errorf("loading last preview deployments: %w", err)
	}

	var providerName string
	if opts.Provider != "" {
		providerName = strings.ToLower(strings.TrimSpace(opts.Provider))
	} else {
		projectCfg, cfgErr := config.LoadProject(ws.Root)
		if cfgErr != nil {
			return summary, fmt.Errorf("loading project config: %w", cfgErr)
		}
		if projectCfg != nil && projectCfg.Provider != "" {
			providerName = strings.ToLower(strings.TrimSpace(projectCfg.Provider))
		}
	}

	if providerName == "" {
		if len(records) == 0 {
			return summary, errors.New("no preview deployments recorded for this workspace")
		}
		if len(records) == 1 {
			for k := range records {
				providerName = k
			}
		} else {
			providers := make([]string, 0, len(records))
			for k := range records {
				providers = append(providers, k)
			}
			sort.Strings(providers)
			return summary, fmt.Errorf("multiple providers have recorded preview deployments (%s); please specify --provider", strings.Join(providers, ", "))
		}
	}
	summary.Provider = providerName

	checkReg := opts.Registry
	if checkReg == nil {
		checkReg = defaultDeployRegistry()
	}
	checkProvider, ok := checkReg.Get(providerName)
	if !ok {
		return summary, fmt.Errorf("orchestrator: provider %q not supported", providerName)
	}
	if _, canDelete := checkProvider.(deploy.PreviewDeleter); !canDelete {
		return summary, fmt.Errorf("provider %q does not support deleting preview deployments", providerName)
	}

	target := records[providerName]
	if target == nil {
		return summary, fmt.Errorf("no preview deployment recorded for provider %q", providerName)
	}

	summary.DeploymentURL = target.URL
	summary.ProviderRef = target.ProviderRef
	if !target.DeployedAt.IsZero() {
		summary.DeployedAt = target.DeployedAt.UTC().Format(time.RFC3339)
	}

	// Safety confirmation before any provider mutation.
	if !opts.Yes {
		if !opts.IsInteractive || opts.JSONMode {
			return summary, errors.New("preview delete requires explicit confirmation: pass --yes to confirm")
		}
		deployedAtStr := "unknown"
		if !target.DeployedAt.IsZero() {
			deployedAtStr = target.DeployedAt.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(out, "\nPreview deployment to delete:\n")
		fmt.Fprintf(out, "  Provider:    %s\n", providerName)
		fmt.Fprintf(out, "  URL:         %s\n", target.URL)
		fmt.Fprintf(out, "  Ref:         %s\n", target.ProviderRef)
		fmt.Fprintf(out, "  Deployed at: %s\n\n", deployedAtStr)
		fmt.Fprint(out, "Proceed with deleting preview deployment? [y/N]: ")

		reader := bufio.NewReader(in)
		line, readErr := reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return summary, fmt.Errorf("reading confirmation: %w", readErr)
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		if answer != "y" && answer != "yes" {
			return summary, errors.New("preview delete cancelled by user")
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

	deleter, ok := provider.(deploy.PreviewDeleter)
	if !ok {
		return summary, fmt.Errorf("provider %q does not support deleting preview deployments", providerName)
	}

	if !opts.JSONMode {
		fmt.Fprintf(out, "%s Deleting preview deployment on %s (%s)...\n", styleArrow, providerName, target.URL)
	}

	progressOut := out
	if opts.JSONMode {
		progressOut = io.Discard
	}

	deployInput := deploy.DeployInput{
		WorkspaceRoot:  ws.Root,
		SessionDir:     sessDir,
		Environment:    "preview",
		Token:          token,
		ProgressWriter: progressOut,
	}

	if err := deleter.DeletePreview(ctx, target, deployInput); err != nil {
		return summary, fmt.Errorf("preview delete failed: %w", err)
	}

	if err := RemoveLastPreview(atlasDir, providerName, target); err != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to remove preview deployment record: %v\n", err)
	}

	if !opts.JSONMode {
		fmt.Fprintf(out, "%s Deleted preview deployment %s\n", cliutil.IconSuccess, target.URL)
	}

	return summary, nil
}
