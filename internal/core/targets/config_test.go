package targets_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"github.com/AliyahZombie/SubShare/internal/testsupport/clienttest"
)

func openDir(t *testing.T, path string) *privatefs.Dir {
	t.Helper()
	d, err := privatefs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func registry(t *testing.T, path string) *targets.Registry {
	t.Helper()
	r, err := targets.NewRegistry(openDir(t, path),
		targets.Adapter{ID: "first", Name: "First", CLI: &clienttest.Executable{Kind: "cli"}, Desktop: &clienttest.Executable{Kind: "app"}},
		targets.Adapter{ID: "another", Name: "Another", Desktop: &clienttest.Executable{Kind: "app"}},
		targets.Adapter{ID: "terminal", Name: "Terminal", CLI: &clienttest.Executable{Kind: "cli"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func get(t *testing.T, r *targets.Registry, id string) *targets.Target {
	t.Helper()
	target, err := r.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func TestRegistrationAndCapabilityValidation(t *testing.T) {
	d := openDir(t, clienttest.StateDir(t))
	app := targets.Adapter{ID: "one", Name: "One", CLI: &clienttest.Executable{Kind: "cli"}}
	for _, a := range [][]targets.Adapter{
		nil, {app, app}, {{ID: "none", Name: "None"}}, {{ID: "unnamed", CLI: app.CLI}},
	} {
		if _, err := targets.NewRegistry(d, a...); err == nil {
			t.Fatal("invalid application registration accepted", a)
		}
	}
	for _, id := range []string{"", "../other", "ONE", "foo_bar", "a/b", "one ", strings.Repeat("a", 49)} {
		app.ID = id
		if _, err := targets.NewRegistry(d, app); err == nil {
			t.Fatal("invalid application id", id)
		}
	}
	r := registry(t, d.Path)
	list := r.List()
	if len(list) != 3 || list[0].ID != "first" || list[1].CLI || list[2].Desktop {
		t.Fatal(list)
	}
	list[0].ID = "changed"
	if r.List()[0].ID != "first" {
		t.Fatal("catalog leaked mutable metadata")
	}
	if _, err := r.Get("changed"); err == nil {
		t.Fatal("invalid selection fell back to a registered application")
	}
	terminal, another := get(t, r, "terminal"), get(t, r, "another")
	if _, err := terminal.DetectApp(t.Context()); err == nil {
		t.Fatal("GUI discovery called on a CLI-only application")
	}
	if _, err := terminal.SetTargetPath(t.Context(), "app", ""); err == nil {
		t.Fatal("cleared an unsupported capability")
	}
	if _, err := another.Resolve("cli"); err == nil || !strings.Contains(err.Error(), "unsupported_target") {
		t.Fatal("resolved a CLI on a desktop-only application", err)
	}
	if _, err := another.SetTargetPath(t.Context(), "invalid", "file"); err == nil {
		t.Fatal("accepted invalid kind")
	}
	for _, target := range []*targets.Target{terminal, another} {
		report, err := target.DetectTargets(t.Context())
		if err != nil || report.Application != target.Info() || (report.CLI != nil) != target.Info().CLI || (report.App != nil) != target.Info().Desktop {
			t.Fatal(report, err)
		}
	}
}

func TestSharedTargetPaths(t *testing.T) {
	path := clienttest.StateDir(t)
	cli, desktop := registry(t, path), registry(t, path)
	dir := openDir(t, path)
	first, second := get(t, cli, "first"), get(t, desktop, "another")
	if initial, err := first.LoadConfig(); err != nil || initial != (targets.ClientConfig{AppID: "first"}) {
		t.Fatal(initial, err)
	}
	if err := dir.Write("targets.json", []byte(`{"other-build_cli_path":"keep"}`)); err != nil {
		t.Fatal(err)
	}
	var writes sync.WaitGroup
	for _, w := range []struct {
		app         *targets.Target
		kind, value string
	}{{first, "cli", "test-cli"}, {get(t, desktop, "first"), "app", "test-app"}, {second, "app", "second-app"}} {
		writes.Go(func() {
			if _, err := w.app.SetTargetPath(t.Context(), w.kind, w.value); err != nil {
				t.Error(err)
			}
		})
	}
	writes.Wait()
	for _, r := range []*targets.Registry{cli, desktop} {
		cfg, err := get(t, r, "first").LoadConfig()
		if err != nil || cfg.AppPath != "test-app" || cfg.CLIPath != "test-cli" {
			t.Fatal(cfg, err)
		}
	}
	b, err := dir.Read("targets.json", 1024)
	var data map[string]string
	if err != nil || json.Unmarshal(b, &data) != nil || len(data) != 4 || data["other-build_cli_path"] != "keep" || data["another_app_path"] != "second-app" {
		t.Fatal("unexpected values in target configuration", string(b), err)
	}
	if _, err := first.SetTargetPath(t.Context(), "app", ""); err != nil {
		t.Fatal(err)
	}
	if cfg, err := first.LoadConfig(); err != nil || cfg.CLIPath != "test-cli" || cfg.AppPath != "" {
		t.Fatal(cfg, err)
	}
	if cfg, err := first.Reset(); err != nil || cfg != (targets.ClientConfig{AppID: "first"}) {
		t.Fatal(cfg, err)
	}
	if _, err := second.SetTargetPath(t.Context(), "app", "invalid"); err == nil {
		t.Fatal("accepted invalid executable")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := second.SetTargetPath(ctx, "app", "cancelled"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if cfg, err := get(t, cli, "another").LoadConfig(); err != nil || cfg.AppPath != "second-app" {
		t.Fatal(cfg, err)
	}
}

func TestCorruptTargetFileIsPreserved(t *testing.T) {
	path := clienttest.StateDir(t)
	r := registry(t, path)
	dir := openDir(t, path)
	for _, data := range []string{"null", `{"a":{}}`, "{"} {
		if err := dir.Write("targets.json", []byte(data)); err != nil {
			t.Fatal(err)
		}
		if _, err := get(t, r, "first").Reset(); !errors.Is(err, privatefs.ErrPrivate) {
			t.Fatal(err)
		}
		if got, err := dir.Read("targets.json", 1024); err != nil || string(got) != data {
			t.Fatal("overwrote invalid configuration", err)
		}
	}
}
