package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	ShellRCStartMarker = "# >>> subshare shim >>>"
	shellRCEndMarker   = "# <<< subshare shim <<<"
)

type ShellRCStatus struct {
	Shell      string `json:"shell"`
	Path       string `json:"path"`
	Exists     bool   `json:"exists"`
	Installed  bool   `json:"installed"`
	UpToDate   bool   `json:"up_to_date"`
	BlockLines string `json:"block_lines"`
}

type ShellRCPreview struct {
	Shell     string `json:"shell"`
	Path      string `json:"path"`
	Action    string `json:"action"`
	Installed bool   `json:"installed"`
	Changed   bool   `json:"changed"`
	Diff      string `json:"diff"`
	Block     string `json:"block"`
}

func (c *Manager) shellRCPathAndBlock(shell string) (path, block string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	binDir := filepath.Join(c.Dir.Path, "bin")
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "bash":
		path = filepath.Join(home, ".bashrc")
		block = ShellRCStartMarker + "\n" + "export PATH=" + ShellQuote(binDir) + ":\"$PATH\"\n" + shellRCEndMarker + "\n"
	case "zsh":
		path = filepath.Join(home, ".zshrc")
		block = ShellRCStartMarker + "\n" + "export PATH=" + ShellQuote(binDir) + ":\"$PATH\"\n" + shellRCEndMarker + "\n"
	case "fish":
		path = filepath.Join(home, ".config", "fish", "conf.d", "subshare.fish")
		block = ShellRCStartMarker + "\n" + "fish_add_path --prepend " + ShellQuote(binDir) + "\n" + shellRCEndMarker + "\n"
	case "powershell":
		path = filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1")
		block = ShellRCStartMarker + "\n" + "$env:PATH = " + psSingleQuote(binDir) + " + ';' + $env:PATH\n" + shellRCEndMarker + "\n"
	case "windows-powershell":
		path = filepath.Join(home, "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1")
		block = ShellRCStartMarker + "\n" + "$env:PATH = " + psSingleQuote(binDir) + " + ';' + $env:PATH\n" + shellRCEndMarker + "\n"
	default:
		return "", "", fmt.Errorf("invalid_shell: unsupported shell %q (expected bash, zsh, fish, powershell, or windows-powershell)", shell)
	}
	return path, block, nil
}

func findMarkedBlock(content string) (start, end int, found bool) {
	sIdx := strings.Index(content, ShellRCStartMarker)
	if sIdx < 0 {
		return -1, -1, false
	}
	rest := content[sIdx:]
	eRel := strings.Index(rest, shellRCEndMarker)
	if eRel < 0 {
		return -1, -1, false
	}
	end = sIdx + eRel + len(shellRCEndMarker)
	if end < len(content) && content[end] == '\n' {
		end++
	}
	return sIdx, end, true
}

func applyMarkedBlock(content, block string) string {
	if s, e, ok := findMarkedBlock(content); ok {
		return content[:s] + block + content[e:]
	}
	if content == "" {
		return block
	}
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content + "\n" + block
}

func removeMarkedBlock(content string) string {
	s, e, ok := findMarkedBlock(content)
	if !ok {
		return content
	}
	before := content[:s]
	after := content[e:]
	if strings.HasSuffix(before, "\n\n") && (after == "" || strings.HasPrefix(after, "\n")) {
		before = strings.TrimSuffix(before, "\n")
	}
	return before + after
}

func renderSimpleDiff(path, before, after string) string {
	if before == after {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", path, path)
	beforeLines := splitLinesKeepNonEmpty(before)
	afterLines := splitLinesKeepNonEmpty(after)
	// Show concise hunk around changed lines.
	prefix := 0
	for prefix < len(beforeLines) && prefix < len(afterLines) && beforeLines[prefix] == afterLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(beforeLines)-prefix && suffix < len(afterLines)-prefix &&
		beforeLines[len(beforeLines)-1-suffix] == afterLines[len(afterLines)-1-suffix] {
		suffix++
	}
	ctxStart := max(0, prefix-2)
	for i := ctxStart; i < prefix; i++ {
		fmt.Fprintf(&b, " %s\n", beforeLines[i])
	}
	for i := prefix; i < len(beforeLines)-suffix; i++ {
		fmt.Fprintf(&b, "-%s\n", beforeLines[i])
	}
	for i := prefix; i < len(afterLines)-suffix; i++ {
		fmt.Fprintf(&b, "+%s\n", afterLines[i])
	}
	ctxEnd := min(len(afterLines), len(afterLines)-suffix+2)
	for i := len(afterLines) - suffix; i < ctxEnd; i++ {
		fmt.Fprintf(&b, " %s\n", afterLines[i])
	}
	return b.String()
}

func splitLinesKeepNonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

func readRCFile(path string) (string, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if len(b) > 1<<20 {
		return "", true, fmt.Errorf("shell_rc_too_large: %q exceeds 1 MiB safety limit", path)
	}
	return string(b), true, nil
}

func WriteFileAtomicPreservePerm(path string, data []byte, defaultPerm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	perm := defaultPerm
	if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm()
	}
	f, err := os.CreateTemp(dir, ".subshare-rc-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if runtime.GOOS != "windows" {
		err = f.Chmod(perm)
	}
	if err == nil {
		_, err = f.Write(data)
	}
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	return os.Rename(tmp, path)
}

func (c *Manager) AllShellRCStatus() []ShellRCStatus {
	shells := []string{"bash", "zsh", "fish"}
	if runtime.GOOS == "windows" {
		shells = []string{"powershell", "windows-powershell"}
	}
	out := make([]ShellRCStatus, 0, len(shells))
	for _, sh := range shells {
		path, block, err := c.shellRCPathAndBlock(sh)
		if err != nil {
			continue
		}
		content, exists, rerr := readRCFile(path)
		st := ShellRCStatus{
			Shell:      sh,
			Path:       path,
			Exists:     exists,
			BlockLines: strings.TrimSpace(block),
		}
		if rerr == nil && exists {
			if s, e, ok := findMarkedBlock(content); ok {
				st.Installed = true
				st.UpToDate = content[s:e] == block
			}
		}
		out = append(out, st)
	}
	return out
}

func (c *Manager) PreviewShellRC(shell, action string) (ShellRCPreview, error) {
	if action == "" {
		action = "apply"
	}
	if action != "apply" && action != "remove" {
		return ShellRCPreview{}, fmt.Errorf("invalid_action: unsupported shell-rc action %q (expected apply or remove)", action)
	}
	path, block, err := c.shellRCPathAndBlock(shell)
	if err != nil {
		return ShellRCPreview{}, err
	}
	before, exists, err := readRCFile(path)
	if err != nil {
		return ShellRCPreview{}, err
	}
	_, _, installed := findMarkedBlock(before)
	var after string
	if action == "remove" {
		after = removeMarkedBlock(before)
	} else {
		after = applyMarkedBlock(before, block)
	}
	return ShellRCPreview{
		Shell:     strings.ToLower(strings.TrimSpace(shell)),
		Path:      path,
		Action:    action,
		Installed: installed && exists,
		Changed:   before != after,
		Diff:      renderSimpleDiff(path, before, after),
		Block:     strings.TrimSpace(block),
	}, nil
}

func (c *Manager) ApplyShellRC(shell string) (ShellRCPreview, error) {
	unlock, err := c.Dir.Lock()
	if err != nil {
		return ShellRCPreview{}, err
	}
	defer unlock()
	path, block, err := c.shellRCPathAndBlock(shell)
	if err != nil {
		return ShellRCPreview{}, err
	}
	before, _, err := readRCFile(path)
	if err != nil {
		return ShellRCPreview{}, err
	}
	after := applyMarkedBlock(before, block)
	if before != after {
		if err := WriteFileAtomicPreservePerm(path, []byte(after), 0644); err != nil {
			return ShellRCPreview{}, err
		}
	}
	return ShellRCPreview{
		Shell:     strings.ToLower(strings.TrimSpace(shell)),
		Path:      path,
		Action:    "apply",
		Installed: true,
		Changed:   before != after,
		Diff:      renderSimpleDiff(path, before, after),
		Block:     strings.TrimSpace(block),
	}, nil
}

func (c *Manager) RemoveShellRC(shell string) (ShellRCPreview, error) {
	unlock, err := c.Dir.Lock()
	if err != nil {
		return ShellRCPreview{}, err
	}
	defer unlock()
	path, block, err := c.shellRCPathAndBlock(shell)
	if err != nil {
		return ShellRCPreview{}, err
	}
	before, exists, err := readRCFile(path)
	if err != nil {
		return ShellRCPreview{}, err
	}
	if !exists {
		return ShellRCPreview{
			Shell:     strings.ToLower(strings.TrimSpace(shell)),
			Path:      path,
			Action:    "remove",
			Installed: false,
			Changed:   false,
			Block:     strings.TrimSpace(block),
		}, nil
	}
	after := removeMarkedBlock(before)
	if before != after {
		// For fish conf.d dedicated file, delete file if empty after removal.
		if strings.ToLower(strings.TrimSpace(shell)) == "fish" && strings.TrimSpace(after) == "" {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return ShellRCPreview{}, err
			}
		} else {
			if err := WriteFileAtomicPreservePerm(path, []byte(after), 0644); err != nil {
				return ShellRCPreview{}, err
			}
		}
	}
	return ShellRCPreview{
		Shell:     strings.ToLower(strings.TrimSpace(shell)),
		Path:      path,
		Action:    "remove",
		Installed: false,
		Changed:   before != after,
		Diff:      renderSimpleDiff(path, before, after),
		Block:     strings.TrimSpace(block),
	}, nil
}
