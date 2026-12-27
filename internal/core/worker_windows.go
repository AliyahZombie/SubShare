//go:build windows

package core

import (
	"os/exec"
	"syscall"
)

func configureWorker(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000200}
}
