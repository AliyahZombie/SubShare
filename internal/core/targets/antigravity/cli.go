package antigravity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/native"
)

func knownCLIVersion(v string) bool {
	switch strings.TrimSpace(v) {
	case "1.5.27", "1.5.28", "1.5.29", "1.5.30":
		return true
	}
	return false
}

func (c cli) excludedSelfPaths() (shimPaths []string, selfPath string) {
	name := ShimFileName()
	shimPaths = append(shimPaths, filepath.Join(c.stateDir, "bin", name))
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		def := filepath.Join(home, ".subshare", "bin", name)
		if def != shimPaths[0] {
			shimPaths = append(shimPaths, def)
		}
	}
	if exe, err := os.Executable(); err == nil {
		selfPath = exe
	}
	return shimPaths, selfPath
}

func isSubShareShimFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 128)
	n, _ := f.Read(buf)
	return IsManagedShimContent(buf[:n])
}

func (c cli) validateCLIBinaryPath(candidate string) (resolved string, errCode string, errDetail string) {
	candidate = expandHomePath(candidate)
	if candidate == "" {
		return "", "empty_path", "path is empty"
	}
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return "", "invalid_path", fmt.Sprintf("cannot resolve absolute path %q: %v", candidate, err)
	}
	resolved, err = filepath.EvalSymlinks(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "not_found", fmt.Sprintf("executable %q does not exist", abs)
		}
		return "", "invalid_path", fmt.Sprintf("cannot resolve %q: %v", abs, err)
	}
	st, err := os.Stat(resolved)
	if err != nil {
		return "", "not_found", fmt.Sprintf("cannot stat %q: %v", resolved, err)
	}
	if !st.Mode().IsRegular() {
		return "", "not_executable", fmt.Sprintf("%q is not a regular file (mode=%s)", resolved, st.Mode())
	}
	if !native.IsExecutable(st, resolved) {
		return "", "not_executable", fmt.Sprintf("%q is not executable (mode=%04o)", resolved, st.Mode().Perm())
	}
	shimPaths, selfPath := c.excludedSelfPaths()
	for _, sp := range shimPaths {
		if other, err := os.Stat(sp); err == nil && os.SameFile(st, other) {
			return "", "points_to_shim", fmt.Sprintf("%q points to the SubShare agy shim", candidate)
		}
	}
	if selfPath != "" {
		if other, err := os.Stat(selfPath); err == nil && os.SameFile(st, other) {
			return "", "points_to_subshare", fmt.Sprintf("%q points to the SubShare binary itself", candidate)
		}
	}
	if isSubShareShimFile(resolved) {
		return "", "points_to_shim", fmt.Sprintf("%q is a SubShare agy shim script", resolved)
	}
	return resolved, "", ""
}

func probeCLIVersion(ctx context.Context, resolved string) (version string, compatible string) {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := native.CommandContext(probeCtx, resolved, "--version")
	setHiddenWindow(cmd)
	var out versionOutput
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return "", "unknown"
	}
	raw := strings.TrimSpace(string(out.b))
	if idx := strings.IndexByte(raw, '\n'); idx >= 0 {
		raw = strings.TrimSpace(raw[:idx])
	}
	if raw == "" {
		return "", "unknown"
	}
	if knownCLIVersion(raw) {
		return raw, "known"
	}
	return raw, "unverified"
}

func (c cli) Validate(ctx context.Context, path string) targets.TargetValidation {
	v := targets.TargetValidation{Kind: targets.TargetKindCLI, InputPath: path, Compatible: "unknown"}
	v.ResolvedPath, v.ErrorCode, v.ErrorDetail = c.validateCLIBinaryPath(path)
	v.Valid = v.ErrorCode == ""
	if v.Valid {
		v.Version, v.Compatible = probeCLIVersion(ctx, v.ResolvedPath)
	}
	return v
}

func cliExecutableNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"agy.exe", "agy.cmd", "agy.bat"}
	}
	return []string{"agy"}
}

func commonCLICandidatePaths() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		var common []string
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			common = append(common,
				filepath.Join(local, "agy", "bin", "agy.exe"),
				filepath.Join(local, "Programs", "agy", "agy.exe"),
			)
		}
		if appData := os.Getenv("APPDATA"); appData != "" {
			common = append(common,
				filepath.Join(appData, "npm", "agy.cmd"),
				filepath.Join(appData, "npm", "agy.exe"),
			)
		}
		if home != "" {
			common = append(common,
				filepath.Join(home, ".local", "bin", "agy.exe"),
				filepath.Join(home, "bin", "agy.exe"),
				filepath.Join(home, "scoop", "shims", "agy.exe"),
				filepath.Join(home, ".bun", "bin", "agy.exe"),
				filepath.Join(home, ".volta", "bin", "agy.exe"),
			)
		}
		return common
	case "darwin":
		common := []string{
			"/opt/homebrew/bin/agy",
			"/usr/local/bin/agy",
			"/usr/bin/agy",
		}
		if home != "" {
			common = append(common,
				filepath.Join(home, ".local/bin/agy"),
				filepath.Join(home, "bin/agy"),
				filepath.Join(home, ".npm-global/bin/agy"),
				filepath.Join(home, ".bun/bin/agy"),
				filepath.Join(home, ".volta/bin/agy"),
			)
			if matches, err := filepath.Glob(filepath.Join(home, ".nvm/versions/node/*/bin/agy")); err == nil {
				sort.Sort(sort.Reverse(sort.StringSlice(matches)))
				common = append(common, matches...)
			}
		}
		return common
	default:
		common := []string{
			"/usr/local/bin/agy",
			"/usr/bin/agy",
		}
		if home != "" {
			common = append(common,
				filepath.Join(home, ".local/bin/agy"),
				filepath.Join(home, "bin/agy"),
				filepath.Join(home, ".npm-global/bin/agy"),
				filepath.Join(home, ".bun/bin/agy"),
				filepath.Join(home, ".volta/bin/agy"),
			)
			if matches, err := filepath.Glob(filepath.Join(home, ".nvm/versions/node/*/bin/agy")); err == nil {
				sort.Sort(sort.Reverse(sort.StringSlice(matches)))
				common = append(common, matches...)
			}
		}
		return common
	}
}

func (c cli) discoverCLICandidates(ctx context.Context) ([]targets.TargetCandidate, bool) {
	seen := map[string]bool{}
	var out []targets.TargetCandidate
	sawShimInPath := false

	add := func(candPath, source string) {
		resolved, code, _ := c.validateCLIBinaryPath(candPath)
		if code != "" {
			if source == "path" && code == "points_to_shim" {
				sawShimInPath = true
			}
			return
		}
		if seen[resolved] {
			return
		}
		seen[resolved] = true
		ver, compat := probeCLIVersion(ctx, resolved)
		out = append(out, targets.TargetCandidate{
			Path:         candPath,
			ResolvedPath: resolved,
			Version:      ver,
			Compatible:   compat,
			Source:       source,
		})
	}

	names := cliExecutableNames()
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		for _, n := range names {
			add(filepath.Join(dir, n), "path")
		}
	}

	for _, p := range commonCLICandidatePaths() {
		add(p, "discovered")
	}
	return out, sawShimInPath
}

func (c cli) Detect(ctx context.Context, configured string) targets.TargetStatus {
	candidates, shimOnly := c.discoverCLICandidates(ctx)
	st := detect(ctx, c, targets.TargetKindCLI, "SUBSHARE_AGY", knownCLIVersionRange, configured, candidates)
	if st.Status == "not_found" {
		if shimOnly {
			st.Status = "shim_only"
			st.ErrorCode = "shim_only"
			st.ErrorDetail = "only the SubShare agy shim was found in PATH; install the official agy CLI or configure agy_cli_path"
		} else {
			st.ErrorDetail = "native agy CLI binary not found in PATH or common install locations"
		}
	}
	return st
}

func (c cli) Resolve(configured string) (string, error) {
	if configured := strings.TrimSpace(os.Getenv("SUBSHARE_AGY")); configured != "" {
		resolved, code, detail := c.validateCLIBinaryPath(configured)
		if code == "" {
			return resolved, nil
		}
		return "", fmt.Errorf("%w: SUBSHARE_AGY=%q is not a valid executable native agy binary (%s: %s)", native.ErrNative, configured, code, detail)
	}
	if configured != "" {
		resolved, code, detail := c.validateCLIBinaryPath(configured)
		if code == "" {
			return resolved, nil
		}
		return "", fmt.Errorf("%w: configured agy_cli_path=%q is not a valid executable native agy binary (%s: %s)", native.ErrNative, configured, code, detail)
	}
	// PATH first (preserving original priority), then common installation directories.
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		for _, candName := range cliExecutableNames() {
			if resolved, code, _ := c.validateCLIBinaryPath(filepath.Join(dir, candName)); code == "" {
				return resolved, nil
			}
		}
	}
	for _, cand := range commonCLICandidatePaths() {
		if resolved, code, _ := c.validateCLIBinaryPath(cand); code == "" {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("%w: native \"agy\" binary not found in PATH or common locations (excluding SubShare shims); install official agy CLI, set agy_cli_path, or set SUBSHARE_AGY", native.ErrNative)
}

type versionOutput struct{ b []byte }

func (b *versionOutput) Write(p []byte) (int, error) {
	n := len(p)
	if len(b.b) < 256 {
		p = p[:min(len(p), 256-len(b.b))]
		b.b = append(b.b, p...)
	}
	return n, nil
}

const (
	ShimMarker    = "# SubShare agy PATH shim v1\n"
	WinShimMarker = "rem SubShare agy PATH shim v1"
)

func ShimFileName() string {
	if runtime.GOOS == "windows" {
		return "agy.cmd"
	}
	return "agy"
}

func IsManagedShimContent(b []byte) bool {
	if bytes.HasPrefix(b, []byte("#!/bin/sh\n"+ShimMarker)) {
		return true
	}
	if bytes.HasPrefix(b, []byte("@echo off\r\n"+WinShimMarker)) || bytes.HasPrefix(b, []byte("@echo off\n"+WinShimMarker)) {
		return true
	}
	return false
}
