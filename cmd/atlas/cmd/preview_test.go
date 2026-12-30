package cmd

import (
	"slices"
	"testing"
)

func TestPreviewDeleteCommandRegistration(t *testing.T) {
	preview, _, err := rootCmd.Find([]string{"preview"})
	if err != nil || preview == nil || preview.Name() != "preview" {
		t.Fatalf("expected preview subcommand on rootCmd, got cmd=%v err=%v", preview, err)
	}

	del, _, err := rootCmd.Find([]string{"preview", "delete"})
	if err != nil || del == nil || del.Name() != "delete" {
		t.Fatalf("expected preview delete subcommand, got cmd=%v err=%v", del, err)
	}
	if !slices.Contains(del.Aliases, "rm") {
		t.Errorf("expected alias 'rm' on preview delete, got %v", del.Aliases)
	}

	rm, _, err := rootCmd.Find([]string{"preview", "rm"})
	if err != nil || rm == nil || rm.Name() != "delete" {
		t.Fatalf("expected preview rm to resolve to delete, got cmd=%v err=%v", rm, err)
	}

	for _, flag := range []string{"provider", "dir", "workspace", "yes"} {
		if del.Flags().Lookup(flag) == nil {
			t.Errorf("expected flag --%s on preview delete", flag)
		}
	}
	if f := del.Flags().Lookup("yes"); f == nil || f.Shorthand != "y" {
		t.Errorf("expected -y shorthand for --yes, got %v", f)
	}
	if del.InheritedFlags().Lookup("json") == nil {
		t.Errorf("expected persistent flag --json to be inherited by preview delete")
	}
}
