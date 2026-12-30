//go:build unix

package probe

import (
	"os/exec"
	"syscall"
)

// prepare legt eine eigene Prozessgruppe an und beendet sie bei Abbruch vollständig.
func prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

func lowerPriority(pid int) { _ = syscall.Setpriority(syscall.PRIO_PGRP, pid, 10) }
