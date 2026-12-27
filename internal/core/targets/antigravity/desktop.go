package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/native"
)

// resolveAppWrapper inspects small shell wrapper scripts (e.g. distro /usr/bin/antigravity)
// to locate the real Electron binary sitting alongside resources/app.asar.
func resolveAppWrapper(scriptPath string) (string, bool) {
	st, err := os.Stat(scriptPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > 16384 {
		return "", false
	}
	b, err := os.ReadFile(scriptPath)
	if err != nil || !bytes.HasPrefix(b, []byte("#!")) {
		return "", false
	}
	var candidates []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "exec ") {
			rest := strings.TrimSpace(strings.TrimPrefix(line, "exec "))
			fields := splitSimpleShellFields(rest)
			for _, f := range fields {
				if strings.HasPrefix(f, "/") && strings.Contains(strings.ToLower(f), "antigravity") {
					candidates = append(candidates, f)
				}
			}
		}
	}
	// Also check standard companion locations when a distro wrapper script is used.
	candidates = append(candidates,
		"/usr/share/antigravity/antigravity",
		"/opt/Antigravity/antigravity",
		"/opt/antigravity/antigravity",
	)
	for _, cand := range candidates {
		if cand == scriptPath {
			continue
		}
		resolved, err := filepath.EvalSymlinks(cand)
		if err != nil {
			continue
		}
		if _, err := native.Resolve(resolved); err != nil {
			continue
		}
		if _, err := native.AppMetadata(resolved); err == nil {
			return resolved, true
		}
	}
	return "", false
}

func splitSimpleShellFields(s string) []string {
	var fields []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case ' ', '\t':
			if cur.Len() > 0 {
				fields = append(fields, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		fields = append(fields, cur.String())
	}
	return fields
}

func (c desktop) validateAppBinaryPath(candidate string) (resolved, version, compatible, errCode, errDetail string) {
	candidate = expandHomePath(candidate)
	if candidate == "" {
		return "", "", "unknown", "empty_path", "path is empty"
	}
	candidate = native.ResolveAppBundle(candidate)
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return "", "", "unknown", "invalid_path", fmt.Sprintf("cannot resolve absolute path %q: %v", candidate, err)
	}
	resolved, err = filepath.EvalSymlinks(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", "unknown", "not_found", fmt.Sprintf("executable %q does not exist", abs)
		}
		return "", "", "unknown", "invalid_path", fmt.Sprintf("cannot resolve %q: %v", abs, err)
	}
	if _, err := native.Resolve(resolved); err != nil {
		return "", "", "unknown", "not_executable", err.Error()
	}
	ver, err := native.AppMetadata(resolved)
	if err != nil {
		if runtime.GOOS == "linux" {
			if unwrapped, ok := resolveAppWrapper(resolved); ok {
				if v2, e2 := native.AppMetadata(unwrapped); e2 == nil {
					compat := "unverified"
					if v2 == native.AppVersion {
						compat = "known"
					}
					return unwrapped, v2, compat, "", ""
				}
			}
		}
		return "", "", "unknown", "missing_app_asar", fmt.Sprintf("%v (select the real Antigravity binary alongside resources/app.asar or .app bundle)", err)
	}
	compat := "unverified"
	if ver == native.AppVersion {
		compat = "known"
	}
	return resolved, ver, compat, "", ""
}

func (c desktop) Validate(_ context.Context, path string) targets.TargetValidation {
	v := targets.TargetValidation{Kind: targets.TargetKindApp, InputPath: path}
	v.ResolvedPath, v.Version, v.Compatible, v.ErrorCode, v.ErrorDetail = c.validateAppBinaryPath(path)
	v.Valid = v.ErrorCode == ""
	return v
}

func parseDesktopExec(desktopPath string) string {
	b, err := os.ReadFile(desktopPath)
	if err != nil {
		return ""
	}
	inEntry := false
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inEntry = line == "[Desktop Entry]"
			continue
		}
		if !inEntry || !strings.HasPrefix(line, "Exec=") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(line, "Exec="))
		fields := splitSimpleShellFields(val)
		if len(fields) == 0 {
			return ""
		}
		return fields[0]
	}
	return ""
}

func (c desktop) discoverAppCandidates() []targets.TargetCandidate {
	seen := map[string]bool{}
	var out []targets.TargetCandidate

	add := func(candPath, source string) {
		if candPath == "" {
			return
		}
		resolved, ver, compat, code, _ := c.validateAppBinaryPath(candPath)
		if code != "" {
			return
		}
		if seen[resolved] {
			return
		}
		seen[resolved] = true
		out = append(out, targets.TargetCandidate{
			Path:         candPath,
			ResolvedPath: resolved,
			Version:      ver,
			Compatible:   compat,
			Source:       source,
		})
	}

	appPathNames := []string{"antigravity"}
	if runtime.GOOS == "windows" {
		appPathNames = []string{"Antigravity.exe", "antigravity.exe"}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		for _, n := range appPathNames {
			add(filepath.Join(dir, n), "path")
		}
	}

	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		var common []string
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			common = append(common, filepath.Join(local, "Programs", "Antigravity", "Antigravity.exe"))
		}
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			common = append(common, filepath.Join(pf, "Antigravity", "Antigravity.exe"))
		}
		if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
			common = append(common, filepath.Join(pf86, "Antigravity", "Antigravity.exe"))
		}
		for _, p := range common {
			add(p, "discovered")
		}
	case "darwin":
		common := []string{
			"/Applications/Antigravity.app/Contents/MacOS/Antigravity",
		}
		if home != "" {
			common = append(common, filepath.Join(home, "Applications", "Antigravity.app", "Contents", "MacOS", "Antigravity"))
		}
		for _, p := range common {
			add(p, "discovered")
		}
	default:
		common := []string{
			"/usr/bin/antigravity",
			"/usr/share/antigravity/antigravity",
			"/opt/Antigravity/antigravity",
			"/opt/antigravity/antigravity",
		}
		if home != "" {
			common = append(common, filepath.Join(home, ".local/opt/antigravity/antigravity"))
		}
		for _, p := range common {
			add(p, "discovered")
		}

		desktopDirs := []string{"/usr/share/applications"}
		if home != "" {
			desktopDirs = append(desktopDirs, filepath.Join(home, ".local/share/applications"))
		}
		for _, dir := range desktopDirs {
			matches, err := filepath.Glob(filepath.Join(dir, "*antigravity*.desktop"))
			if err != nil {
				continue
			}
			sort.Strings(matches)
			for _, m := range matches {
				if execPath := parseDesktopExec(m); execPath != "" {
					add(execPath, "discovered")
				}
			}
		}
	}
	return out
}

func (c desktop) Detect(ctx context.Context, configured string) targets.TargetStatus {
	st := detect(ctx, c, targets.TargetKindApp, "SUBSHARE_AGY_APP", native.AppVersion, configured, c.discoverAppCandidates())
	if st.Status == "not_found" {
		st.ErrorDetail = "Antigravity App binary not found in PATH or common install locations"
	}
	return st
}

// Resolve finds the Antigravity App binary honoring env -> targets.json -> PATH -> discovered.
func (c desktop) Resolve(configured string) (string, error) {
	if envVal := strings.TrimSpace(os.Getenv("SUBSHARE_AGY_APP")); envVal != "" {
		resolved, _, _, code, detail := c.validateAppBinaryPath(envVal)
		if code != "" {
			return "", fmt.Errorf("%w: SUBSHARE_AGY_APP=%q: %s", native.ErrApp, envVal, detail)
		}
		return resolved, nil
	}
	if configured != "" {
		resolved, _, _, code, detail := c.validateAppBinaryPath(configured)
		if code != "" {
			return "", fmt.Errorf("%w: configured agy_app_path=%q: %s", native.ErrApp, configured, detail)
		}
		return resolved, nil
	}
	candidates := c.discoverAppCandidates()
	if len(candidates) > 0 {
		return candidates[0].ResolvedPath, nil
	}
	return "", fmt.Errorf("%w: \"antigravity\" executable not found in PATH, targets.json, or common install locations", native.ErrApp)
}
