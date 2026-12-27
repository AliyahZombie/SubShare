package shell

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/core/targets/antigravity"
	"github.com/AliyahZombie/SubShare/internal/native"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
)

type Manager struct{ Dir *privatefs.Dir }

type ShimSnippets struct {
	Bash       string `json:"bash,omitempty"`
	Zsh        string `json:"zsh,omitempty"`
	Fish       string `json:"fish,omitempty"`
	PowerShell string `json:"powershell,omitempty"`
	CMD        string `json:"cmd,omitempty"`
}

type ShimStatus struct {
	State              string          `json:"state"`
	Installed          bool            `json:"installed"`
	Managed            bool            `json:"managed"`
	ShimPath           string          `json:"shim_path"`
	BinDir             string          `json:"bin_dir"`
	TargetBinary       string          `json:"target_binary,omitempty"`
	CurrentBinary      string          `json:"current_binary,omitempty"`
	TargetStateDir     string          `json:"target_state_dir,omitempty"`
	InPath             bool            `json:"in_path"`
	PathIndex          int             `json:"path_index"`
	EffectiveAGYInPath string          `json:"effective_agy_in_path,omitempty"`
	Snippets           ShimSnippets    `json:"snippets"`
	ShellRC            []ShellRCStatus `json:"shell_rc"`
	ErrorDetail        string          `json:"error_detail,omitempty"`
}

func ShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

func psSingleQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func shimSnippets(binDir string) ShimSnippets {
	if runtime.GOOS == "windows" {
		return ShimSnippets{
			PowerShell: "$env:PATH = " + psSingleQuote(binDir) + " + ';' + $env:PATH",
			CMD:        fmt.Sprintf(`set "PATH=%s;%%PATH%%"`, binDir),
		}
	}
	shLine := "export PATH=" + ShellQuote(binDir) + ":\"$PATH\""
	fishLine := "fish_add_path --prepend " + ShellQuote(binDir)
	return ShimSnippets{
		Bash: shLine,
		Zsh:  shLine,
		Fish: fishLine,
	}
}

func currentExecutableResolved() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved
	}
	return exe
}

func ParseShimExecLine(script []byte) (targetBinary, stateDir string) {
	lines := strings.Split(strings.ReplaceAll(string(script), "\r\n", "\n"), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.EqualFold(line, "@echo off") || strings.HasPrefix(strings.ToLower(line), "rem ") {
			continue
		}
		if strings.HasPrefix(line, "exec ") {
			fields := parseShellSingleQuotedFields(strings.TrimPrefix(line, "exec "))
			if len(fields) >= 1 {
				targetBinary = fields[0]
			}
			for i := 1; i+1 < len(fields); i++ {
				if fields[i] == "--state-dir" {
					stateDir = fields[i+1]
					break
				}
			}
			return targetBinary, stateDir
		}
		// Windows .cmd invocation: "<exe>" --state-dir "<stateDir>" run-agy %*
		fields := parseShellSingleQuotedFields(line)
		if len(fields) >= 1 {
			targetBinary = fields[0]
		}
		for i := 1; i+1 < len(fields); i++ {
			if fields[i] == "--state-dir" {
				stateDir = fields[i+1]
				break
			}
		}
		return targetBinary, stateDir
	}
	return "", ""
}

func parseShellSingleQuotedFields(s string) []string {
	var fields []string
	var cur strings.Builder
	inField := false
	i := 0
	for i < len(s) {
		ch := s[i]
		if ch == ' ' || ch == '\t' {
			if inField {
				fields = append(fields, cur.String())
				cur.Reset()
				inField = false
			}
			i++
			continue
		}
		inField = true
		if ch == '\'' {
			i++
			for i < len(s) && s[i] != '\'' {
				cur.WriteByte(s[i])
				i++
			}
			if i < len(s) && s[i] == '\'' {
				i++
			}
			continue
		}
		if ch == '"' {
			i++
			for i < len(s) && s[i] != '"' {
				cur.WriteByte(s[i])
				i++
			}
			if i < len(s) && s[i] == '"' {
				i++
			}
			continue
		}
		cur.WriteByte(ch)
		i++
	}
	if inField {
		fields = append(fields, cur.String())
	}
	return fields
}

func sameExecutablePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if pathsEqual(filepath.Clean(a), filepath.Clean(b)) {
		_, err := os.Stat(a)
		return err == nil
	}
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return false
	}
	return os.SameFile(sa, sb)
}

func pathsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func effectiveAGYNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"agy.cmd", "agy.exe", "agy.bat", "agy"}
	}
	return []string{"agy"}
}

func (c *Manager) ShimStatus() (ShimStatus, error) {
	binDir := filepath.Join(c.Dir.Path, "bin")
	shimPath := filepath.Join(binDir, antigravity.ShimFileName())
	curBin := currentExecutableResolved()
	st := ShimStatus{
		State:         "not_installed",
		ShimPath:      shimPath,
		BinDir:        binDir,
		CurrentBinary: curBin,
		PathIndex:     -1,
		Snippets:      shimSnippets(binDir),
		ShellRC:       c.AllShellRCStatus(),
	}

	// Inspect PATH order and effective `agy` hit.
	pathDirs := filepath.SplitList(os.Getenv("PATH"))
	cleanBinDir := filepath.Clean(binDir)
	resolvedBinDir, _ := filepath.EvalSymlinks(binDir)
	for idx, dir := range pathDirs {
		if dir == "" {
			continue
		}
		cleanDir := filepath.Clean(dir)
		if !st.InPath {
			if pathsEqual(cleanDir, cleanBinDir) {
				st.InPath = true
				st.PathIndex = idx
			} else if resolvedBinDir != "" {
				if r, err := filepath.EvalSymlinks(dir); err == nil && pathsEqual(r, resolvedBinDir) {
					st.InPath = true
					st.PathIndex = idx
				}
			}
		}
		if st.EffectiveAGYInPath == "" {
			for _, name := range effectiveAGYNames() {
				cand := filepath.Join(dir, name)
				if info, err := os.Stat(cand); err == nil && native.IsExecutable(info, cand) {
					st.EffectiveAGYInPath = cand
					break
				}
			}
		}
	}

	info, err := os.Lstat(shimPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		st.State = "conflict"
		st.ErrorDetail = fmt.Sprintf("unable to inspect %q: %v", shimPath, err)
		return st, nil
	}
	if !info.Mode().IsRegular() {
		st.State = "conflict"
		st.ErrorDetail = fmt.Sprintf("existing path %q is not a regular file (mode=%s)", shimPath, info.Mode())
		return st, nil
	}
	f, err := openNoFollowPath(shimPath)
	if err != nil {
		st.State = "conflict"
		st.ErrorDetail = fmt.Sprintf("unable to open %q: %v", shimPath, err)
		return st, nil
	}
	b, readErr := io.ReadAll(io.LimitReader(f, 8192))
	f.Close()
	if readErr != nil {
		st.State = "conflict"
		st.ErrorDetail = fmt.Sprintf("unable to read %q: %v", shimPath, readErr)
		return st, nil
	}
	if !antigravity.IsManagedShimContent(b) {
		st.State = "conflict"
		st.ErrorDetail = fmt.Sprintf("existing file %q is not a SubShare-managed agy shim; remove it manually before installing", shimPath)
		return st, nil
	}

	st.Installed = true
	st.Managed = true
	targetBin, targetState := ParseShimExecLine(b)
	st.TargetBinary = targetBin
	st.TargetStateDir = targetState

	// Verify target binary and state dir match.
	targetStale := false
	if targetBin == "" {
		targetStale = true
		st.ErrorDetail = "shim script is missing an exec target binary"
	} else if _, err := os.Stat(targetBin); err != nil {
		targetStale = true
		st.ErrorDetail = fmt.Sprintf("shim target binary %q no longer exists", targetBin)
	} else if curBin != "" && !sameExecutablePath(targetBin, curBin) {
		targetStale = true
		st.ErrorDetail = fmt.Sprintf("shim points to %q instead of current subshare binary %q", targetBin, curBin)
	} else if targetState != "" && !pathsEqual(filepath.Clean(targetState), filepath.Clean(c.Dir.Path)) {
		targetStale = true
		st.ErrorDetail = fmt.Sprintf("shim points to state dir %q instead of %q", targetState, c.Dir.Path)
	}

	if targetStale {
		st.State = "stale_target"
		return st, nil
	}
	if !st.InPath {
		st.State = "installed_not_in_path"
		return st, nil
	}
	if st.EffectiveAGYInPath != "" {
		effInfo, errEff := os.Stat(st.EffectiveAGYInPath)
		if errEff != nil || !os.SameFile(info, effInfo) {
			st.State = "shadowed"
			st.ErrorDetail = fmt.Sprintf("PATH resolves agy to %q before %q", st.EffectiveAGYInPath, shimPath)
			return st, nil
		}
	}
	st.State = "active"
	return st, nil
}

func (c *Manager) Shim(action string, out io.Writer) error {
	if action != "install" && action != "remove" && action != "repair" {
		return fmt.Errorf("invalid_shim_action: unsupported shim action %q (expected \"install\", \"remove\", \"repair\", or \"status\")", action)
	}
	unlock, e := c.Dir.Lock()
	if e != nil {
		return e
	}
	defer unlock()
	if e = c.Dir.Root.Mkdir("bin", 0700); e != nil && !errors.Is(e, os.ErrExist) {
		return e
	}
	d, e := privatefs.OpenWithin(c.Dir.Root, "bin")
	if e != nil {
		return e
	}
	defer d.Close()
	name := antigravity.ShimFileName()
	shimPath := filepath.Join(d.Path, name)
	existing, e := d.Root.Lstat(name)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if e == nil {
		if !existing.Mode().IsRegular() {
			return fmt.Errorf("shim_path_conflict: existing path %q is not a regular file (mode=%s); remove it manually before running 'subshare shim %s'", shimPath, existing.Mode(), action)
		}
		f, e := openNoFollowRoot(d.Root, name)
		if e != nil {
			return e
		}
		b, e := io.ReadAll(io.LimitReader(f, 8192))
		f.Close()
		if e != nil {
			return e
		}
		if !antigravity.IsManagedShimContent(b) {
			return fmt.Errorf("shim_path_conflict: existing file %q is not a SubShare-managed agy shim; refusing to overwrite or remove", shimPath)
		}
	}
	if action == "remove" {
		if existing != nil {
			return d.Root.Remove(name)
		}
		return nil
	}
	executable, e := os.Executable()
	if e != nil {
		return e
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	var script string
	if runtime.GOOS == "windows" {
		script = "@echo off\r\n" + antigravity.WinShimMarker + "\r\n\"" + executable + "\" --state-dir \"" + c.Dir.Path + "\" run-agy %*\r\n"
	} else {
		script = "#!/bin/sh\n" + antigravity.ShimMarker + "exec " + ShellQuote(executable) + " --state-dir " + ShellQuote(c.Dir.Path) + " run-agy \"$@\"\n"
	}
	if e = d.Write(name, []byte(script)); e != nil {
		return e
	}
	if runtime.GOOS != "windows" {
		if e = d.Root.Chmod(name, 0700); e != nil {
			return e
		}
	}
	if action == "repair" {
		fmt.Fprintln(out, "Shim repaired.")
	} else {
		fmt.Fprintln(out, "Shim installed. To enable it in this shell:")
	}
	if runtime.GOOS == "windows" {
		fmt.Fprintln(out, shimSnippets(filepath.Join(c.Dir.Path, "bin")).PowerShell)
	} else {
		fmt.Fprintln(out, "export PATH="+ShellQuote(filepath.Join(c.Dir.Path, "bin"))+":\"$PATH\"")
	}
	return nil
}
