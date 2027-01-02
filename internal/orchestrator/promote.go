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
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/cliutil"
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/workspace"
)

// PromoteOptions configures a preview-to-production promotion invocation.
type PromoteOptions struct {
	To            string
	Provider      string
	Yes           bool
	IsInteractive bool
	JSONMode      bool
	HealthCheck   deploy.HealthCheckOptions
	Input         io.Reader        // optional, defaults to os.Stdin
	Output        io.Writer        // optional, defaults to os.Stdout
	Registry      *deploy.Registry // optional, for dependency injection in tests
}

// PromoteSummary holds the structured outcome of a promotion.
type PromoteSummary struct {
	Success       bool    `json:"success"`
	Provider      string  `json:"provider,omitempty"`
	DeploymentURL string  `json:"deployment_url,omitempty"`
	ProviderRef   string  `json:"provider_ref,omitempty"`
	DeployedAt    string  `json:"deployed_at,omitempty"`
	DurationSec   float64 `json:"duration_sec"`
	Error         string  `json:"error,omitempty"`
}

// Promote promotes an existing tested preview deployment to production.
func Promote(ctx context.Context, workspacePath string, opts PromoteOptions) (summary *PromoteSummary, retErr error) {
	startTime := time.Now()
	in := opts.Input
	if in == nil {
		in = os.Stdin
	}
	out := opts.Output
	if out == nil {
		out = os.Stdout
	}

	summary = &PromoteSummary{}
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
	entries, err := LoadHistory(atlasDir)
	if err != nil {
		return summary, fmt.Errorf("loading deployment history: %w", err)
	}

	entry, err := FindHistoryEntry(entries, opts.To)
	if err != nil {
		return summary, err
	}
	if !strings.EqualFold(entry.Environment, "preview") {
		return summary, fmt.Errorf("deployment %q is in environment %q, not preview; only preview deployments can be promoted", entry.ID, entry.Environment)
	}
	if opts.Provider != "" && !strings.EqualFold(opts.Provider, entry.Provider) {
		return summary, fmt.Errorf("deployment %q belongs to provider %q, not %q", opts.To, entry.Provider, opts.Provider)
	}

	providerName := strings.ToLower(strings.TrimSpace(entry.Provider))
	target := &deploy.Deployment{
		URL:         entry.URL,
		Provider:    providerName,
		ProviderRef: entry.ProviderRef,
		SiteID:      entry.SiteID,
		ServiceID:   entry.ServiceID,
		ProjectID:   entry.ProjectID,
		Environment: entry.Environment,
		DeployedAt:  entry.DeployedAt,
	}

	summary.Provider = providerName
	summary.DeploymentURL = target.URL
	summary.ProviderRef = target.ProviderRef
	if !target.DeployedAt.IsZero() {
		summary.DeployedAt = target.DeployedAt.UTC().Format(time.RFC3339)
	}

	// Check provider capability before prompting.
	checkReg := opts.Registry
	if checkReg == nil {
		checkReg = defaultDeployRegistry()
	}
	checkProvider, ok := checkReg.Get(providerName)
	if !ok {
		return summary, fmt.Errorf("orchestrator: provider %q not supported", providerName)
	}
	if _, ok := checkProvider.(deploy.Promoter); !ok {
		return summary, fmt.Errorf("provider %q does not support promoting preview deployments to production", providerName)
	}

	// Safety confirmation before any provider mutation.
	if !opts.Yes {
		if !opts.IsInteractive || opts.JSONMode {
			return summary, errors.New("promote requires explicit confirmation: pass --yes to confirm")
		}
		deployedAtStr := "unknown"
		if !target.DeployedAt.IsZero() {
			deployedAtStr = target.DeployedAt.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(out, "\nPromote preview deployment to production:\n")
		fmt.Fprintf(out, "  ID:          %s\n", entry.ID)
		fmt.Fprintf(out, "  Provider:    %s\n", providerName)
		fmt.Fprintf(out, "  URL:         %s\n", target.URL)
		fmt.Fprintf(out, "  Ref:         %s\n", target.ProviderRef)
		fmt.Fprintf(out, "  Deployed at: %s\n\n", deployedAtStr)
		fmt.Fprint(out, "Proceed with promotion to production? [y/N]: ")

		reader := bufio.NewReader(in)
		line, readErr := reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return summary, fmt.Errorf("reading confirmation: %w", readErr)
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		if answer != "y" && answer != "yes" {
			return summary, errors.New("promote cancelled by user")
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
	promoter, ok := provider.(deploy.Promoter)
	if !ok {
		return summary, fmt.Errorf("provider %q does not support promoting preview deployments to production", providerName)
	}

	if !opts.JSONMode {
		fmt.Fprintf(out, "%s Promoting %s preview %s to production...\n", styleArrow, providerName, target.URL)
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

	promoted, err := promoter.Promote(ctx, target, deployInput)
	if err != nil {
		return summary, fmt.Errorf("promote failed: %w", err)
	}

	if !opts.JSONMode {
		fmt.Fprintf(out, "%s Promotion executed. Verifying health...\n", styleArrow)
	}

	now := time.Now().UTC()
	var prodDep deploy.Deployment
	if promoted != nil {
		prodDep = *promoted
	} else {
		prodDep = *target
	}
	if prodDep.URL == "" {
		prodDep.URL = target.URL
	}
	if prodDep.Provider == "" {
		prodDep.Provider = providerName
	}
	if prodDep.ProviderRef == "" {
		prodDep.ProviderRef = target.ProviderRef
	}
	if prodDep.SiteID == "" {
		prodDep.SiteID = target.SiteID
	}
	if prodDep.ServiceID == "" {
		prodDep.ServiceID = target.ServiceID
	}
	if prodDep.ProjectID == "" {
		prodDep.ProjectID = target.ProjectID
	}
	prodDep.Environment = "production"
	if prodDep.DeployedAt.IsZero() {
		prodDep.DeployedAt = now
	}

	summary.DeploymentURL = prodDep.URL
	summary.ProviderRef = prodDep.ProviderRef

	if err := runHealthCheck(ctx, provider, &prodDep, opts.HealthCheck); err != nil {
		if histErr := AppendHistory(atlasDir, HistoryEntry{
			SessionID:   filepath.Base(sessDir),
			Provider:    providerName,
			Environment: "production",
			CommitSHA:   entry.CommitSHA,
			URL:         prodDep.URL,
			ProviderRef: prodDep.ProviderRef,
			SiteID:      prodDep.SiteID,
			ServiceID:   prodDep.ServiceID,
			ProjectID:   prodDep.ProjectID,
			Healthy:     false,
			DeployedAt:  prodDep.DeployedAt,
		}); histErr != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to persist deployment history: %v\n", histErr)
		}
		return summary, fmt.Errorf("promoted deployment failed health check: %w", err)
	}

	if saveErr := SaveLastHealthy(atlasDir, providerName, &prodDep); saveErr != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to persist last healthy deployment: %v\n", saveErr)
	}
	if histErr := AppendHistory(atlasDir, HistoryEntry{
		SessionID:   filepath.Base(sessDir),
		Provider:    providerName,
		Environment: "production",
		CommitSHA:   entry.CommitSHA,
		URL:         prodDep.URL,
		ProviderRef: prodDep.ProviderRef,
		SiteID:      prodDep.SiteID,
		ServiceID:   prodDep.ServiceID,
		ProjectID:   prodDep.ProjectID,
		Healthy:     true,
		DeployedAt:  prodDep.DeployedAt,
	}); histErr != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to persist deployment history: %v\n", histErr)
	}

	summary.DeployedAt = prodDep.DeployedAt.UTC().Format(time.RFC3339)

	if !opts.JSONMode {
		fmt.Fprintf(out, "%s Successfully promoted %s to production\n", cliutil.IconSuccess, prodDep.URL)
	}

	return summary, nil
}
