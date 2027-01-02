package cmd

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Yashh56/atlas/internal/config"
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/orchestrator"
	"github.com/Yashh56/atlas/internal/workspace"
)

var (
	promoteProviderFlag      string
	promoteDirFlag           string
	promoteWorkspaceFlag     string
	promoteYesFlag           bool
	promoteHealthPathFlag    string
	promoteHealthStatusFlag  []int
	promoteHealthTimeoutFlag time.Duration
)

var promoteCmd = &cobra.Command{
	Use:   "promote <id> [path]",
	Short: "Promote a preview deployment to production",
	Long:  "Promote an existing tested preview deployment recorded in .atlas/history.json to production without rebuilding.",
	Args:  cobra.RangeArgs(1, 2),
	RunE:  runPromote,
}

func init() {
	promoteCmd.Flags().StringVar(&promoteProviderFlag, "provider", "", "deployment provider (vercel, netlify)")
	promoteCmd.Flags().StringVar(&promoteDirFlag, "dir", "", "target subdirectory within a monorepo (e.g. apps/web)")
	promoteCmd.Flags().StringVar(&promoteWorkspaceFlag, "workspace", "", "target package name within a monorepo (e.g. web or @myorg/web)")
	promoteCmd.Flags().BoolVarP(&promoteYesFlag, "yes", "y", false, "confirm promotion without prompting")
	promoteCmd.Flags().StringVar(&promoteHealthPathFlag, "health-path", "", "custom HTTP path for post-promotion health check (e.g. /api/health)")
	promoteCmd.Flags().IntSliceVar(&promoteHealthStatusFlag, "health-status", nil, "expected HTTP status code(s) for health check (e.g. 200,204)")
	promoteCmd.Flags().DurationVar(&promoteHealthTimeoutFlag, "health-timeout", 0, "per-request timeout for health check (e.g. 10s)")
}

func runPromote(cmd *cobra.Command, args []string) error {
	targetID := args[0]
	targetPath := "."
	if len(args) > 1 {
		targetPath = args[1]
	} else if pathFlag != "" {
		targetPath = pathFlag
	}

	dir := promoteDirFlag
	if dir == "" {
		dir = dirFlag
	}
	wsPkg := promoteWorkspaceFlag
	if wsPkg == "" {
		wsPkg = workspaceFlag
	}

	ws, err := workspace.ResolveWithSubdir(targetPath, dir, wsPkg)
	if err != nil {
		return err
	}
	if !ws.Exists {
		return fmt.Errorf("workspace path %q does not exist", targetPath)
	}

	loadWorkspaceEnv(ws)

	projectCfg, err := config.LoadProject(ws.Root)
	if err != nil {
		return err
	}

	provider := promoteProviderFlag
	healthPath := promoteHealthPathFlag
	healthStatus := promoteHealthStatusFlag
	healthTimeout := promoteHealthTimeoutFlag

	if projectCfg != nil {
		if !cmd.Flags().Changed("health-path") && projectCfg.HealthCheck.Path != "" {
			healthPath = projectCfg.HealthCheck.Path
		}
		if !cmd.Flags().Changed("health-status") && len(projectCfg.HealthCheck.Status) > 0 {
			healthStatus = projectCfg.HealthCheck.Status
		}
		if !cmd.Flags().Changed("health-timeout") {
			if d := projectCfg.HealthCheck.ParsedTimeout(); d > 0 {
				healthTimeout = d
			}
		}
	}

	if provider != "" {
		pLower := strings.ToLower(strings.TrimSpace(provider))
		if plannedProviders[pLower] {
			return fmt.Errorf("provider %q is planned for v0.3.0 and not yet supported. Supported providers: %s", provider, formatSupportedProviders())
		}
		if !supportedProviders[pLower] {
			return fmt.Errorf("unknown provider %q — supported providers: %s", provider, formatSupportedProviders())
		}
		provider = pLower
	}

	for _, code := range healthStatus {
		if code < 100 || code > 599 {
			return fmt.Errorf("invalid --health-status %d: HTTP status code must be between 100 and 599", code)
		}
	}
	if healthTimeout < 0 {
		return fmt.Errorf("invalid --health-timeout %s: duration must not be negative", healthTimeout)
	}

	isInteractive := term.IsTerminal(int(os.Stdin.Fd()))
	if promoteYesFlag || jsonFlag {
		isInteractive = false
	}

	opts := orchestrator.PromoteOptions{
		To:            targetID,
		Provider:      provider,
		Yes:           promoteYesFlag,
		IsInteractive: isInteractive,
		JSONMode:      jsonFlag,
		HealthCheck: deploy.HealthCheckOptions{
			Path:             healthPath,
			ExpectedStatuses: healthStatus,
			Timeout:          healthTimeout,
		},
	}

	_, err = orchestrator.Promote(cmd.Context(), ws.Root, opts)
	return err
}
