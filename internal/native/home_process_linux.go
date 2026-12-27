package native

import (
	"bytes"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strconv"
)

// StopHomeProcesses reaps detached native helpers as well as process groups.
// A pidfd prevents signaling an unrelated process if its PID gets reused.
func StopHomeProcesses(home string) {
	entries, _ := os.ReadDir("/proc")
	marker := []byte("HOME=" + home)
	for _, entry := range entries {
		pid, e := strconv.Atoi(entry.Name())
		if e != nil || pid == os.Getpid() {
			continue
		}
		fd, e := unix.PidfdOpen(pid, 0)
		if e != nil {
			continue
		}
		b, e := os.ReadFile(filepath.Join("/proc", entry.Name(), "environ"))
		if e == nil {
			for _, v := range bytes.Split(b, []byte{0}) {
				if bytes.Equal(v, marker) {
					unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
					break
				}
			}
		}
		unix.Close(fd)
	}
}
