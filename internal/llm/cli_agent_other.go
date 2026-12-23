//go:build !windows

package llm

import (
	"os/exec"
	"syscall"
)

func configureCmdShim(_ *exec.Cmd, _ string, _ []string) {}

func configureCmdProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
