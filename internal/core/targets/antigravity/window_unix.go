//go:build unix

package antigravity

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

func setHiddenWindow(_ *exec.Cmd) {}
func (desktop) RunningPIDs() []int {
	switch runtime.GOOS {
	case "linux":
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return nil
		}
		selfPID := os.Getpid()
		var pids []int
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			pid, err := strconv.Atoi(entry.Name())
			if err != nil || pid <= 1 || pid == selfPID {
				continue
			}
			commBytes, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "comm"))
			if err != nil {
				continue
			}
			comm := strings.TrimSpace(string(commBytes))
			if comm != "antigravity" {
				continue
			}
			// Exclude child helper processes if cmdline has --type= (renderer/gpu/utility)
			cmdline, _ := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
			if bytes.Contains(cmdline, []byte("--type=")) {
				continue
			}
			pids = append(pids, pid)
		}
		sort.Ints(pids)
		return pids
	case "darwin":
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,comm=,args=").Output()
		if err != nil {
			return nil
		}
		selfPID := os.Getpid()
		var pids []int
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			pid, err := strconv.Atoi(fields[0])
			if err != nil || pid <= 1 || pid == selfPID {
				continue
			}
			comm := strings.ToLower(filepath.Base(fields[1]))
			if comm != "antigravity" {
				continue
			}
			if strings.Contains(line, "--type=") {
				continue
			}
			pids = append(pids, pid)
		}
		sort.Ints(pids)
		return pids
	default:
		return nil
	}
}
