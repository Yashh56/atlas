//go:build windows

package llm

import (
	"os/exec"
	"syscall"
)

func configureCmdShim(cmd *exec.Cmd, name string, args []string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: buildCmdShimCommandLine(name, args),
	}
}
