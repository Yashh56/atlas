//go:build !windows

package llm

import "os/exec"

func configureCmdShim(_ *exec.Cmd, _ string, _ []string) {}
