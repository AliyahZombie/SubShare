// Package desktop contains the Wails-facing application service. The only
// methods exposed to the webview are explicit operations with typed results.
package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/AliyahZombie/SubShare/internal/core"
	"github.com/AliyahZombie/SubShare/internal/core/nativeprofile"
	"github.com/AliyahZombie/SubShare/internal/core/targets"
)

// Host is implemented by the native window and dialogs. No Wails runtime is
// required for the service or shared core tests.
type Host interface {
	PickApp(name string) (string, error)
	SaveReport() (string, error)
	Autostart() (bool, error)
	SetAutostart(enabled bool) error
	Configure(core.Preferences)
	Quit()
}
type Service struct {
	client *core.Core
	host   Host
}

func New(c *core.Core, host Host) *Service {
	return &Service{client: c, host: host}
}

func (s *Service) Profiles() (core.Profiles, error) { return s.client.Profiles() }
func (s *Service) Login(ctx context.Context, name, server, key string, replace bool) (core.Profiles, error) {
	return s.client.Login(ctx, name, server, key, replace)
}
func (s *Service) Select(name string) (core.Profiles, error) { return s.client.Select(name) }
func (s *Service) Remove(name string) (core.Profiles, error) {
	if !core.ValidName(name) {
		return core.Profiles{}, errors.New("remove_profile: specify a saved profile name")
	}
	return s.client.Remove(name)
}

func (s *Service) session(revision string) (*core.Session, error) {
	if revision == "" {
		return nil, errors.New("no_selection: select a server for this desktop")
	}
	return s.client.Session(revision)
}
func (s *Service) Account(ctx context.Context, revision string) (core.Account, error) {
	a, e := s.session(revision)
	if e != nil {
		return core.Account{}, e
	}
	return a.Me(ctx)
}
func (s *Service) Balance(ctx context.Context, revision string) (core.Wallet, error) {
	a, e := s.session(revision)
	if e != nil {
		return core.Wallet{}, e
	}
	return a.Balance(ctx)
}
func (s *Service) Requests(ctx context.Context, revision string) (core.Attempts, error) {
	a, e := s.session(revision)
	if e != nil {
		return core.Attempts{}, e
	}
	return a.Requests(ctx)
}
func (s *Service) Ledger(ctx context.Context, revision, before string) (core.Ledger, error) {
	a, e := s.session(revision)
	if e != nil {
		return core.Ledger{}, e
	}
	return a.Ledger(ctx, before)
}
func (s *Service) Bill(ctx context.Context, revision, id string) (core.Bill, error) {
	a, e := s.session(revision)
	if e != nil {
		return core.Bill{}, e
	}
	return a.Bill(ctx, id)
}
func (s *Service) Cancel(ctx context.Context, revision, id string) error {
	a, e := s.session(revision)
	if e != nil {
		return e
	}
	return a.Cancel(ctx, id)
}
func (s *Service) Models(ctx context.Context, revision string) (core.Catalog, error) {
	a, e := s.session(revision)
	if e != nil {
		return core.Catalog{}, e
	}
	return a.Models(ctx)
}
func (s *Service) Pool(ctx context.Context, revision string) (core.Pool, error) {
	a, e := s.session(revision)
	if e != nil {
		return core.Pool{}, e
	}
	return a.Pool(ctx)
}

func (s *Service) LegacyStatus() (core.LegacyStatus, error) {
	return s.client.LegacyStatus()
}

func (s *Service) RecoverLocal(ctx context.Context, revision string) (core.RecoveryResult, error) {
	return s.client.RecoverLocal(ctx, revision)
}

func (s *Service) NativeRecovery(id string) (nativeprofile.Status, error) {
	return s.client.NativeRecovery(id)
}
func (s *Service) RecoverNative(ctx context.Context, id string) (nativeprofile.Status, error) {
	return s.client.RecoverNative(ctx, id)
}

func (s *Service) Applications() []targets.Info {
	return s.client.DesktopApplications()
}

func (s *Service) Installation(ctx context.Context, id string) (core.Installation, error) {
	l, err := s.client.Launcher(id)
	if err != nil {
		return core.Installation{}, err
	}
	return l.Installation(ctx)
}

func (s *Service) PickApp(id string) (string, error) {
	l, err := s.client.Launcher(id)
	if err != nil {
		return "", err
	}
	return s.host.PickApp(l.Info().Name)
}

func (s *Service) SaveAppPath(ctx context.Context, id, path string) (core.Installation, error) {
	l, err := s.client.Launcher(id)
	if err != nil {
		return core.Installation{}, err
	}
	return l.SaveAppPath(ctx, path)
}

func (s *Service) Launch(ctx context.Context, id, revision string) (core.AppState, error) {
	l, err := s.client.Launcher(id)
	if err != nil {
		return core.AppState{}, err
	}
	p, err := s.client.Profiles()
	if err != nil {
		return core.AppState{}, err
	}
	expected := revision
	if revision == "" {
		if p.Active != core.Local {
			return core.AppState{}, errors.New("native_launch_revision: refresh the selected server before launching")
		}
		expected = core.Local
	}
	return l.LaunchSelected(ctx, nil, expected)
}

func (s *Service) AppState(id string) (core.AppState, error) {
	l, err := s.client.Launcher(id)
	if err != nil {
		return core.AppState{}, err
	}
	return l.State(), nil
}

func (s *Service) Preferences() (core.Preferences, error) { return s.client.Preferences() }
func (s *Service) SavePreferences(prefs core.Preferences) error {
	if err := s.client.SavePreferences(prefs); err != nil {
		return err
	}
	s.host.Configure(prefs)
	return nil
}
func (s *Service) Autostart() (bool, error)        { return s.host.Autostart() }
func (s *Service) SetAutostart(enabled bool) error { return s.host.SetAutostart(enabled) }
func (s *Service) Quit()                           { s.host.Quit() }
func (s *Service) Diagnostics() core.Diagnostics   { return s.client.Diagnostics() }

// Export only an allowlist. No URLs, profile names, usernames, filesystem
// paths, environment, tokens or request payloads are included.
func (s *Service) ExportReport(ctx context.Context, id string) (bool, error) {
	l, err := s.client.Launcher(id)
	if err != nil {
		return false, err
	}
	path, e := s.host.SaveReport()
	if path == "" || e != nil {
		return false, e
	}
	d := s.client.Diagnostics()
	install, e := l.Installation(ctx)
	if e != nil {
		return false, e
	}
	b, e := json.MarshalIndent(map[string]any{
		"time": time.Now().UTC(), "version": d.Version, "platform": d.Platform,
		"client": d.Client, "storage": d.Storage,
		"installation": install.App.Status, "app_version": install.App.Version,
		"app_id": install.AppID, "runtime": l.State().Phase,
	}, "", "  ")
	if e != nil {
		return false, e
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(e, os.ErrExist) {
		return false, fmt.Errorf("report_exists: choose another file name")
	}
	if e != nil {
		return false, e
	}
	_, e = f.Write(append(b, '\n'))
	return e == nil, errors.Join(e, f.Close())
}
