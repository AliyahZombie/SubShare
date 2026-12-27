//go:build unix

package core

import (
	"os/exec"
	"syscall"
)

func configureWorker(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
