//go:build unix && !linux

package native

import "syscall"

func setPdeathsig(_ *syscall.SysProcAttr) {}
