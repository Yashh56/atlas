//go:build windows

package llm

import (
	"os/exec"
	"testing"
)

func TestConfigureCmdProcess_PreservesShimCmdLine(t *testing.T) {
	cmd := exec.Command("example")
	configureCmdShim(cmd, `C:\tools\codex.cmd`, []string{"exec"})
	wantCmdLine := cmd.SysProcAttr.CmdLine

	configureCmdProcess(cmd)

	if cmd.Cancel == nil {
		t.Fatal("expected cmd.Cancel to be configured")
	}
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CmdLine != wantCmdLine {
		t.Fatalf("expected SysProcAttr.CmdLine %q to be preserved, got %+v", wantCmdLine, cmd.SysProcAttr)
	}
}
