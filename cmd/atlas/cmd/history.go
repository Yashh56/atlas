package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Yashh56/atlas/internal/orchestrator"
	"github.com/Yashh56/atlas/internal/workspace"
)

var (
	historyProviderFlag  string
	historyEnvFlag       string
	historyLimitFlag     int
	historyDirFlag       string
	historyWorkspaceFlag string
)

var historyCmd = &cobra.Command{
	Use:   "history [path]",
	Short: "List recorded deployments for a workspace",
	Long:  "Display deployment history recorded in .atlas/history.json, newest first.",
	Args:  cobra.MaximumNArgs(1),
	RunE:  runHistory,
}

func init() {
	historyCmd.Flags().StringVar(&historyProviderFlag, "provider", "", "filter by deployment provider (vercel, render, netlify, railway)")
	historyCmd.Flags().StringVar(&historyEnvFlag, "env", "", "filter by environment (preview or production)")
	historyCmd.Flags().IntVar(&historyLimitFlag, "limit", 20, "maximum number of deployments to show")
	historyCmd.Flags().StringVar(&historyDirFlag, "dir", "", "target subdirectory within a monorepo (e.g. apps/web)")
	historyCmd.Flags().StringVar(&historyWorkspaceFlag, "workspace", "", "target package name within a monorepo (e.g. web or @myorg/web)")
}

func runHistory(cmd *cobra.Command, args []string) error {
	targetPath := resolveTargetPath(args)

	dir := historyDirFlag
	if dir == "" {
		dir = dirFlag
	}
	wsPkg := historyWorkspaceFlag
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

	envFilter := strings.ToLower(strings.TrimSpace(historyEnvFlag))
	if envFilter != "" && envFilter != "preview" && envFilter != "production" {
		return fmt.Errorf("invalid --env %q: must be preview or production", historyEnvFlag)
	}
	providerFilter := strings.ToLower(strings.TrimSpace(historyProviderFlag))

	entries, err := orchestrator.LoadHistory(filepath.Join(ws.Root, ".atlas"))
	if err != nil {
		return fmt.Errorf("loading deployment history: %w", err)
	}

	filtered := make([]orchestrator.HistoryEntry, 0, len(entries))
	for _, e := range entries {
		if providerFilter != "" && !strings.EqualFold(e.Provider, providerFilter) {
			continue
		}
		if envFilter != "" && !strings.EqualFold(e.Environment, envFilter) {
			continue
		}
		filtered = append(filtered, e)
		if historyLimitFlag > 0 && len(filtered) >= historyLimitFlag {
			break
		}
	}

	if jsonFlag {
		data, err := json.MarshalIndent(filtered, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	}

	if len(filtered) == 0 {
		fmt.Println("No deployments recorded yet.")
		return nil
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tENV\tPROVIDER\tCOMMIT\tHEALTH\tDEPLOYED\tURL")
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
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			e.ID, e.Environment, e.Provider, commit, health, deployed, e.URL)
	}
	return tw.Flush()
}
