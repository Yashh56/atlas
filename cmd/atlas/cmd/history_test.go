package cmd

import "testing"

func TestHistoryCommandRegisteredAndFlags(t *testing.T) {
	found := false
	for _, c := range rootCmd.Commands() {
		if c.Name() == "history" {
			found = true
			for _, flagName := range []string{"provider", "env", "limit", "dir", "workspace"} {
				if c.Flags().Lookup(flagName) == nil {
					t.Errorf("expected history command flag --%s to be registered", flagName)
				}
			}
			break
		}
	}
	if !found {
		t.Fatal("expected history subcommand to be registered on rootCmd")
	}

	if rollbackCmd.Flags().Lookup("to") == nil {
		t.Fatal("expected rollback command flag --to to be registered")
	}
}
