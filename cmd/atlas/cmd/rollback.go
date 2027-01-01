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
	rollbackProviderFlag      string
	rollbackToFlag            string
	rollbackDirFlag           string
	rollbackWorkspaceFlag     string
	rollbackYesFlag           bool
	rollbackHealthPathFlag    string
	rollbackHealthStatusFlag  []int
	rollbackHealthTimeoutFlag time.Duration
)

var rollbackCmd = &cobra.Command{
	Use:   "rollback [path]",
	Short: "Roll back to the last healthy deployment",
	Long:  "Roll back a workspace to its last recorded healthy deployment without running a new build.",
	Args:  cobra.MaximumNArgs(1),
	RunE:  runRollback,
}

func init() {
	rollbackCmd.Flags().StringVar(&rollbackProviderFlag, "provider", "", "deployment provider (vercel, render, netlify, railway)")
	rollbackCmd.Flags().StringVar(&rollbackToFlag, "to", "", "target deployment ID, provider ref, or commit SHA prefix from atlas history")
	rollbackCmd.Flags().StringVar(&rollbackDirFlag, "dir", "", "target subdirectory within a monorepo (e.g. apps/web)")
	rollbackCmd.Flags().StringVar(&rollbackWorkspaceFlag, "workspace", "", "target package name within a monorepo (e.g. web or @myorg/web)")
	rollbackCmd.Flags().BoolVarP(&rollbackYesFlag, "yes", "y", false, "confirm rollback without prompting")
	rollbackCmd.Flags().BoolVar(&rollbackYesFlag, "non-interactive", false, "run non-interactively (alias for -y/--yes)")
	rollbackCmd.Flags().StringVar(&rollbackHealthPathFlag, "health-path", "", "custom HTTP path for post-rollback health check (e.g. /api/health)")
	rollbackCmd.Flags().IntSliceVar(&rollbackHealthStatusFlag, "health-status", nil, "expected HTTP status code(s) for health check (e.g. 200,204)")
	rollbackCmd.Flags().DurationVar(&rollbackHealthTimeoutFlag, "health-timeout", 0, "per-request timeout for health check (e.g. 10s)")
}

func resolveTargetPath(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	if pathFlag != "" {
		return pathFlag
	}
	return "."
}

func runRollback(cmd *cobra.Command, args []string) error {
	targetPath := resolveTargetPath(args)

	dir := rollbackDirFlag
	if dir == "" {
		dir = dirFlag
	}
	wsPkg := rollbackWorkspaceFlag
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

	provider := rollbackProviderFlag
	healthPath := rollbackHealthPathFlag
	healthStatus := rollbackHealthStatusFlag
	healthTimeout := rollbackHealthTimeoutFlag

	if projectCfg != nil {
		if !cmd.Flags().Changed("provider") && strings.TrimSpace(rollbackToFlag) == "" && projectCfg.Provider != "" {
			provider = projectCfg.Provider
		}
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
	if rollbackYesFlag || jsonFlag {
		isInteractive = false
	}

	opts := orchestrator.RollbackOptions{
		Provider:      provider,
		To:            rollbackToFlag,
		Yes:           rollbackYesFlag,
		IsInteractive: isInteractive,
		JSONMode:      jsonFlag,
		HealthCheck: deploy.HealthCheckOptions{
			Path:             healthPath,
			ExpectedStatuses: healthStatus,
			Timeout:          healthTimeout,
		},
	}

	_, err = orchestrator.Rollback(cmd.Context(), ws.Root, opts)
	return err
}
