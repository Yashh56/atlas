//go:build windows

package llm

import (
	"os/exec"
	"strconv"
	"syscall"
)

func configureCmdShim(cmd *exec.Cmd, name string, args []string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: buildCmdShimCommandLine(name, args),
	}
}

func configureCmdProcess(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
