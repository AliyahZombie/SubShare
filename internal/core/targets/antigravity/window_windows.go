//go:build windows

package antigravity

import (
	"os/exec"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func setHiddenWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// Polling the graphical application's state should not start a tasklist.exe
// process on every timer tick. Only keep the root Antigravity processes.
func (desktop) RunningPIDs() []int {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	parents := map[uint32]uint32{}
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "Antigravity.exe") {
			parents[entry.ProcessID] = entry.ParentProcessID
		}
	}
	var pids []int
	for pid, parent := range parents {
		if _, child := parents[parent]; !child {
			pids = append(pids, int(pid))
		}
	}
	sort.Ints(pids)
	return pids
}
