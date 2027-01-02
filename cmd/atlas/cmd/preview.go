package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Yashh56/atlas/internal/config"
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/orchestrator"
	"github.com/Yashh56/atlas/internal/workspace"
)

var (
	previewDeleteProviderFlag  string
	previewDeleteDirFlag       string
	previewDeleteWorkspaceFlag string
	previewDeleteYesFlag       bool

	previewListProviderFlag  string
	previewListLiveFlag      bool
	previewListLimitFlag     int
	previewListDirFlag       string
	previewListWorkspaceFlag string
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

var previewListCmd = &cobra.Command{
	Use:     "list [path]",
	Aliases: []string{"ls"},
	Short:   "List preview deployments for a workspace",
	Long:    "List preview deployments recorded in .atlas/history.json, or query live preview deployments from the provider with --live.",
	Args:    cobra.MaximumNArgs(1),
	RunE:    runPreviewList,
}

func init() {
	previewDeleteCmd.Flags().StringVar(&previewDeleteProviderFlag, "provider", "", "deployment provider (vercel, netlify, railway)")
	previewDeleteCmd.Flags().StringVar(&previewDeleteDirFlag, "dir", "", "target subdirectory within a monorepo (e.g. apps/web)")
	previewDeleteCmd.Flags().StringVar(&previewDeleteWorkspaceFlag, "workspace", "", "target package name within a monorepo (e.g. web or @myorg/web)")
	previewDeleteCmd.Flags().BoolVarP(&previewDeleteYesFlag, "yes", "y", false, "confirm deletion without prompting")
	previewCmd.AddCommand(previewDeleteCmd)

	previewListCmd.Flags().StringVar(&previewListProviderFlag, "provider", "", "filter by or query deployment provider (vercel, netlify, railway)")
	previewListCmd.Flags().BoolVar(&previewListLiveFlag, "live", false, "query live preview deployments from the provider")
	previewListCmd.Flags().IntVar(&previewListLimitFlag, "limit", 20, "maximum number of preview deployments to show")
	previewListCmd.Flags().StringVar(&previewListDirFlag, "dir", "", "target subdirectory within a monorepo (e.g. apps/web)")
	previewListCmd.Flags().StringVar(&previewListWorkspaceFlag, "workspace", "", "target package name within a monorepo (e.g. web or @myorg/web)")
	previewCmd.AddCommand(previewListCmd)
}

func runPreviewList(cmd *cobra.Command, args []string) error {
	targetPath := resolveTargetPath(args)

	dir := previewListDirFlag
	if dir == "" {
		dir = dirFlag
	}
	wsPkg := previewListWorkspaceFlag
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

	provider := strings.ToLower(strings.TrimSpace(previewListProviderFlag))
	if previewListLiveFlag {
		loadWorkspaceEnv(ws)
		projectCfg, cfgErr := config.LoadProject(ws.Root)
		if cfgErr != nil {
			return cfgErr
		}
		if provider == "" && projectCfg != nil && projectCfg.Provider != "" {
			provider = strings.ToLower(strings.TrimSpace(projectCfg.Provider))
		}
		if provider == "" {
			return fmt.Errorf("--live requires --provider (or provider configured in atlas.yaml)")
		}
		if plannedProviders[provider] {
			return fmt.Errorf("provider %q is planned for v0.3.0 and not yet supported. Supported providers: %s", provider, formatSupportedProviders())
		}
		if !supportedProviders[provider] {
			return fmt.Errorf("unknown provider %q — supported providers: %s", provider, formatSupportedProviders())
		}

		reg := newDeployRegistry()
		p, ok := reg.Get(provider)
		if !ok {
			return fmt.Errorf("provider %q not supported", provider)
		}
		lister, ok := p.(deploy.PreviewLister)
		if !ok {
			return fmt.Errorf("provider %q does not support listing live preview deployments", provider)
		}

		token := resolveProviderTokenBestEffort(provider)
		previews, listErr := lister.ListPreviews(cmd.Context(), deploy.DeployInput{
			WorkspaceRoot: ws.Root,
			SessionDir:    filepath.Join(ws.Root, ".atlas"),
			Environment:   "preview",
			Token:         token,
		})
		if listErr != nil {
			return fmt.Errorf("listing live previews from %s: %w", provider, listErr)
		}
		if previews == nil {
			previews = []*deploy.Deployment{}
		}
		if previewListLimitFlag > 0 && len(previews) > previewListLimitFlag {
			previews = previews[:previewListLimitFlag]
		}

		if jsonFlag {
			data, marshalErr := json.MarshalIndent(previews, "", "  ")
			if marshalErr != nil {
				return marshalErr
			}
			fmt.Println(string(data))
			return nil
		}

		if len(previews) == 0 {
			fmt.Printf("No live preview deployments found on %s.\n", provider)
			return nil
		}

		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "PROVIDER\tENV\tREF\tURL")
		for _, d := range previews {
			ref := d.ProviderRef
			if ref == "" {
				ref = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", d.Provider, d.Environment, ref, d.URL)
		}
		return tw.Flush()
	}

	entries, err := orchestrator.LoadHistory(filepath.Join(ws.Root, ".atlas"))
	if err != nil {
		return fmt.Errorf("loading deployment history: %w", err)
	}

	filtered := make([]orchestrator.HistoryEntry, 0, len(entries))
	for _, e := range entries {
		if !strings.EqualFold(e.Environment, "preview") {
			continue
		}
		if provider != "" && !strings.EqualFold(e.Provider, provider) {
			continue
		}
		filtered = append(filtered, e)
		if previewListLimitFlag > 0 && len(filtered) >= previewListLimitFlag {
			break
		}
	}

	if jsonFlag {
		data, marshalErr := json.MarshalIndent(filtered, "", "  ")
		if marshalErr != nil {
			return marshalErr
		}
		fmt.Println(string(data))
		return nil
	}

	if len(filtered) == 0 {
		fmt.Println("No preview deployments recorded yet.")
		return nil
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPROVIDER\tCOMMIT\tHEALTH\tDEPLOYED\tURL")
	for _, e := range filtered {
		commit := "-"
		if len(e.CommitSHA) > 7 {
			commit = e.CommitSHA[:7]
		} else if e.CommitSHA != "" {
			commit = e.CommitSHA
		}
		health := "fail"
		if e.Healthy {
			health = "ok"
		}
		deployed := "-"
		if !e.DeployedAt.IsZero() {
			deployed = timeSince(e.DeployedAt)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			e.ID, e.Provider, commit, health, deployed, e.URL)
	}
	return tw.Flush()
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
