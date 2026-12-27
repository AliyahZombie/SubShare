// Package antigravity implements local Antigravity discovery and validation.
package antigravity

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/core/targets"
)

const (
	ID                   = "agy"
	knownCLIVersionRange = "1.5.27–1.5.30"
)

type cli struct{ stateDir string }
type desktop struct{}

func Application(stateDir string) targets.Adapter {
	return targets.Adapter{ID: ID, Name: "Antigravity", CLI: cli{stateDir: stateDir}, Desktop: desktop{}}
}

func expandHomePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// Overrides are authoritative, including when invalid. A diagnostic may
// list alternatives but must never select one behind the user's back.
func detect(ctx context.Context, exe targets.Executable, kind, env, known, configured string, candidates []targets.TargetCandidate) targets.TargetStatus {
	if candidates == nil {
		candidates = []targets.TargetCandidate{}
	}
	st := targets.TargetStatus{
		Kind: kind, Status: "not_found", Source: "none", EnvOverride: strings.TrimSpace(os.Getenv(env)),
		ConfiguredPath: configured, Compatible: "unknown", KnownVersions: known, Candidates: candidates,
	}
	if st.EnvOverride != "" || configured != "" {
		path, key := configured, "configured "+ID+"_"+kind+"_path"
		st.Source = "custom"
		if st.EnvOverride != "" {
			path, key, st.Source = st.EnvOverride, env, "env"
		}
		v := exe.Validate(ctx, path)
		if !v.Valid {
			st.Status, st.ErrorCode = "invalid_custom_path", v.ErrorCode
			st.ErrorDetail = fmt.Sprintf("%s=%q: %s", key, path, v.ErrorDetail)
			return st
		}
		st.ResolvedPath, st.Version, st.Compatible = v.ResolvedPath, v.Version, v.Compatible
	} else if len(candidates) > 0 {
		best := candidates[0]
		st.Source, st.ResolvedPath, st.Version, st.Compatible = best.Source, best.ResolvedPath, best.Version, best.Compatible
	} else {
		st.ErrorCode = "not_found"
		return st
	}
	st.Installed = true
	st.Status = "unverified_version"
	if st.Compatible == "known" {
		st.Status = "ready"
	}
	return st
}
