package antigravity

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/native"
)

// Create a non-runnable file next to a minimal ASAR containing only package
// metadata. Discovery must be able to identify it without starting a process.
func fixtureApp(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "Example.exe")
	resources := filepath.Join(dir, "resources")
	if err := os.Mkdir(resources, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("metadata test"), 0700); err != nil {
		t.Fatal(err)
	}
	pkg := fmt.Sprintf(`{"name":"antigravity","version":%q}`, version)
	index := fmt.Sprintf(`{"files":{"package.json":{"size":%d,"offset":"0"}}}`, len(pkg))
	data := make([]byte, 16)
	binary.LittleEndian.PutUint32(data, 4)
	binary.LittleEndian.PutUint32(data[4:], uint32(len(index)+8))
	binary.LittleEndian.PutUint32(data[12:], uint32(len(index)))
	data = append(data, index...)
	data = append(data, pkg...)
	if err := os.WriteFile(filepath.Join(resources, "app.asar"), data, 0600); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(bin)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestDesktopOverrideAndDiscovery(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("SUBSHARE_AGY_APP", "")
	app := Application(t.TempDir()).Desktop
	configured := fixtureApp(t, native.AppVersion)
	override := fixtureApp(t, "99.0.0")
	for _, tc := range []struct{ env, source, status, want string }{
		{"", "custom", "ready", configured},
		{override, "env", "unverified_version", override},
		{filepath.Join(t.TempDir(), "missing.exe"), "env", "invalid_custom_path", ""},
	} {
		t.Setenv("SUBSHARE_AGY_APP", tc.env)
		status := app.Detect(t.Context(), configured)
		if status.ResolvedPath != tc.want || status.Source != tc.source || status.Status != tc.status || status.Kind != "app" || status.ConfiguredPath != configured {
			t.Fatal(status)
		}
		path, err := app.Resolve(configured)
		if (tc.want == "") != (err != nil) || path != tc.want {
			t.Fatalf("resolve %s: %q, %v", tc.source, path, err)
		}
	}
}

func TestCLIRejectsSelfAndShims(t *testing.T) {
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cli := Application(dir).CLI
	if v := cli.Validate(t.Context(), exe); v.Valid || v.ErrorCode != "points_to_subshare" {
		t.Fatal(v)
	}
	shim := filepath.Join(dir, ShimFileName())
	if err := os.WriteFile(shim, []byte("#!/bin/sh\n"+ShimMarker), 0700); err != nil {
		t.Fatal(err)
	}
	if v := cli.Validate(t.Context(), shim); v.Valid || v.ErrorCode != "points_to_shim" {
		t.Fatal(v)
	}
	t.Setenv("SUBSHARE_AGY", shim)
	if _, err := cli.Resolve(exe); err == nil {
		t.Fatal("resolved invalid override")
	}
	if !knownCLIVersion("1.5.30") || knownCLIVersion("99.0.0") {
		t.Fatal("unexpected CLI version policy")
	}
}
