package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Yashh56/atlas/internal/config"
	"github.com/Yashh56/atlas/internal/orchestrator"
	"github.com/Yashh56/atlas/internal/workspace"
)

var (
	previewDeleteProviderFlag  string
	previewDeleteDirFlag       string
	previewDeleteWorkspaceFlag string
	previewDeleteYesFlag       bool
)

var previewCmd = &cobra.Command{
	Use:   "preview",
	Short: "Manage preview deployments",
}

var previewDeleteCmd = &cobra.Command{
	Use:     "delete [path]",
	Aliases: []string{"rm"},
	Short:   "Delete the last recorded preview deployment",
	Long:    "Delete the last recorded preview deployment for a workspace and remove its local record.",
	Args:    cobra.MaximumNArgs(1),
	RunE:    runPreviewDelete,
}

func init() {
	previewDeleteCmd.Flags().StringVar(&previewDeleteProviderFlag, "provider", "", "deployment provider (vercel, netlify, railway)")
	previewDeleteCmd.Flags().StringVar(&previewDeleteDirFlag, "dir", "", "target subdirectory within a monorepo (e.g. apps/web)")
	previewDeleteCmd.Flags().StringVar(&previewDeleteWorkspaceFlag, "workspace", "", "target package name within a monorepo (e.g. web or @myorg/web)")
	previewDeleteCmd.Flags().BoolVarP(&previewDeleteYesFlag, "yes", "y", false, "confirm deletion without prompting")
	previewCmd.AddCommand(previewDeleteCmd)
}

func runPreviewDelete(cmd *cobra.Command, args []string) error {
	targetPath := resolveTargetPath(args)

	dir := previewDeleteDirFlag
	if dir == "" {
		dir = dirFlag
	}
	wsPkg := previewDeleteWorkspaceFlag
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

	provider := previewDeleteProviderFlag
	if projectCfg != nil && !cmd.Flags().Changed("provider") && projectCfg.Provider != "" {
		provider = projectCfg.Provider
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

	isInteractive := term.IsTerminal(int(os.Stdin.Fd()))
	if previewDeleteYesFlag || jsonFlag {
		isInteractive = false
	}

	opts := orchestrator.PreviewDeleteOptions{
		Provider:      provider,
		Yes:           previewDeleteYesFlag,
		IsInteractive: isInteractive,
		JSONMode:      jsonFlag,
	}

	_, err = orchestrator.DeletePreview(cmd.Context(), ws.Root, opts)
	return err
}
