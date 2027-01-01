package cmd

import "testing"

func TestPromoteCommandRegistration(t *testing.T) {
	promote, _, err := rootCmd.Find([]string{"promote"})
	if err != nil || promote == nil || promote.Name() != "promote" {
		t.Fatalf("expected promote subcommand on rootCmd, got cmd=%v err=%v", promote, err)
	}
	for _, flag := range []string{"provider", "dir", "workspace", "yes", "health-path", "health-status", "health-timeout"} {
		if promote.Flags().Lookup(flag) == nil {
			t.Errorf("expected flag --%s on promote", flag)
		}
	}
	if f := promote.Flags().Lookup("yes"); f == nil || f.Shorthand != "y" {
		t.Errorf("expected -y shorthand for --yes, got %v", f)
	}
	if promote.InheritedFlags().Lookup("json") == nil {
		t.Errorf("expected persistent flag --json to be inherited by promote")
	}
}
