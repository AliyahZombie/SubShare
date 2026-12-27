//go:build unix

package native

import (
	"os"

	"golang.org/x/sys/unix"
)

func copyTerminalInput(input, master *os.File, done <-chan struct{}) {
	buf := make([]byte, 4096)
	for {
		select {
		case <-done:
			return
		default:
		}
		fds := []unix.PollFd{{Fd: int32(input.Fd()), Events: unix.POLLIN}}
		n, e := unix.Poll(fds, 100)
		if e != nil {
			if e == unix.EINTR {
				continue
			}
			return
		}
		if n == 0 {
			continue
		}
		n, e = input.Read(buf)
		if e != nil {
			return
		}
		if _, e = master.Write(buf[:n]); e != nil {
			return
		}
	}
}
