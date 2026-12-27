package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/native"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
)

type Preferences struct {
	AppID       string `json:"app_id,omitempty"`
	Theme       string `json:"theme"`
	Language    string `json:"language"`
	CloseToTray bool   `json:"close_to_tray"`
}

func (c *Core) Preferences() (Preferences, error) {
	prefs := Preferences{Theme: "system", Language: "zh-CN", CloseToTray: true}
	b, err := c.dir.Read("desktop.json", 8192)
	if errors.Is(err, os.ErrNotExist) {
		return prefs, nil
	}
	if err != nil {
		return prefs, err
	}
	prefs = Preferences{}
	if e := json.Unmarshal(b, &prefs); e != nil {
		return Preferences{}, fmt.Errorf("desktop_preferences: cannot read settings: %w", e)
	}
	// A different build may omit a previously selected application. Keep
	// unrelated preferences usable and let the UI offer the current catalog.
	if c.launchers[prefs.AppID] == nil {
		prefs.AppID = ""
	}
	return prefs, prefs.validate()
}
func (p Preferences) validate() error {
	if p.Theme != "dark" && p.Theme != "light" && p.Theme != "system" {
		return errors.New("invalid_theme: select light, dark or system")
	}
	if p.Language != "zh-CN" && p.Language != "en" {
		return errors.New("invalid_language: choose en or zh-CN")
	}
	return nil
}
func (c *Core) SavePreferences(p Preferences) error {
	if p.AppID != "" {
		if _, err := c.Launcher(p.AppID); err != nil {
			return err
		}
	}
	if err := p.validate(); err != nil {
		return err
	}
	unlock, e := c.dir.Lock()
	if e != nil {
		return e
	}
	defer unlock()
	b, e := json.MarshalIndent(p, "", "  ")
	if e != nil {
		return e
	}
	return c.dir.Write("desktop.json", b)
}

type AppState struct {
	Requests   int64  `json:"gateway_requests,omitempty"`
	LastStatus int    `json:"gateway_status,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Profile    string `json:"profile,omitempty"`
	AppID      string `json:"app_id"`
	Phase      string `json:"phase"`
	PID        int    `json:"pid"`
}
type Installation struct {
	AppID string               `json:"app_id"`
	App   targets.TargetStatus `json:"app"`
}

func (c *Core) DesktopApplications() []targets.Info {
	apps := make([]targets.Info, 0, len(c.launchers))
	for _, app := range c.Targets.List() {
		if app.Desktop {
			apps = append(apps, app)
		}
	}
	return apps
}

func (c *Core) Launcher(id string) (*Launcher, error) {
	if l := c.launchers[id]; l != nil {
		return l, nil
	}
	if _, err := c.Targets.Get(id); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("unsupported_target: %s has no graphical application", id)
}

// Launcher serialises competing launches and reaps children, without tying an
// independent native application to the lifetime of the launcher window.
type Launcher struct {
	core    *Core
	mu      sync.Mutex
	current AppState
	updates chan struct{}
	target  *targets.Target
	gateway *gatewayRun
}

func (l *Launcher) Info() targets.Info { return l.target.Info() }

// Desktop checks only the graphical application's metadata.
func (l *Launcher) Installation(ctx context.Context) (Installation, error) {
	app, err := l.target.DetectApp(ctx)
	return Installation{AppID: l.Info().ID, App: app}, err
}

func (l *Launcher) SaveAppPath(ctx context.Context, path string) (Installation, error) {
	if _, err := l.target.SetTargetPath(ctx, targets.TargetKindApp, path); err != nil {
		return Installation{}, err
	}
	return l.Installation(ctx)
}

func (l *Launcher) State() AppState {
	l.mu.Lock()
	state := l.current
	l.mu.Unlock()
	if state.Mode == "server" {
		if session, ok := l.recordedState(); ok && session.PID == state.PID {
			return session
		}
	}
	if state.Phase != "" {
		return state
	}
	if pids := l.target.RunningAppPIDs(); len(pids) > 0 {
		if session, ok := l.recordedState(); ok && slices.Contains(pids, session.PID) {
			return session
		}
		return AppState{AppID: l.Info().ID, Phase: "running", PID: pids[0], Mode: "external"}
	}
	return AppState{AppID: l.Info().ID, Phase: "idle"}
}
func (l *Launcher) recordedState() (AppState, bool) {
	unlock, err := l.core.dir.Lock()
	if err != nil {
		return AppState{}, false
	}
	defer unlock()
	b, err := l.core.dir.Read("app-"+l.Info().ID+"-session.json", 8192)
	var session AppState
	if err == nil && json.Unmarshal(b, &session) == nil && session.AppID == l.Info().ID && session.Phase == "running" && session.PID > 0 && session.Mode == "server" {
		return session, true
	}
	return AppState{}, false
}
func (l *Launcher) set(s AppState) {
	l.mu.Lock()
	l.current = s
	l.mu.Unlock()
	l.signal()
}
func (l *Launcher) signal() {
	select {
	case l.updates <- struct{}{}:
	default:
	}
}
func (l *Launcher) Launch(ctx context.Context, args []string) (AppState, error) {
	return l.LaunchSelected(ctx, args, "")
}

func (l *Launcher) LaunchSelected(ctx context.Context, args []string, revision string) (AppState, error) {
	selected, session, err := l.core.launchSelection(revision)
	if err != nil {
		return AppState{}, err
	}
	if state := l.State(); state.Phase != "idle" {
		return state, fmt.Errorf("already_running: close the running %s window before changing its server", l.Info().Name)
	}
	if session == nil {
		return l.startSelected(ctx, args, nil, Local)
	}
	return l.launchWorker(ctx, args, selected.Revision)
}

// RunForeground uses the same guard, validation and executable resolution as
// Launch, then waits for the child and preserves the native exit status.
func (l *Launcher) RunForeground(ctx context.Context, args []string, in *os.File, out, stderr io.Writer) (int, error) {
	var code int
	_, err := l.startSelected(ctx, args, func(cmd *exec.Cmd) error {
		var e error
		code, e = native.RunApp(ctx, cmd, in, out, stderr)
		return e
	}, "")
	return code, err
}
func (l *Launcher) startSelected(ctx context.Context, args []string, wait func(*exec.Cmd) error, revision string) (AppState, error) {
	lock, ok, err := privatefs.TryLockFile(filepath.Join(l.core.dir.Path, "app-"+l.Info().ID+"-launch.lock"))
	if err != nil {
		return AppState{}, err
	}
	if !ok {
		return AppState{}, errors.New("launch_busy: application is already starting")
	}
	defer privatefs.UnlockFile(lock)
	if state := l.State(); state.Phase != "idle" {
		return state, fmt.Errorf("already_running: switch to the existing %s window", l.Info().Name)
	}
	l.set(AppState{AppID: l.Info().ID, Phase: "starting"})
	defer func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.current.Phase == "starting" {
			l.current = AppState{}
			l.signal()
		}
	}()
	path, e := l.target.Resolve(targets.TargetKindApp)
	if e != nil {
		return AppState{}, e
	}
	if e = ctx.Err(); e != nil {
		return AppState{}, e
	}
	run, e := l.core.prepareGateway(ctx, l.target, targets.TargetKindApp, revision)
	if e != nil {
		return AppState{}, e
	}
	l.gateway = run
	defer func() { l.gateway = nil }()
	keep := false
	defer func() {
		if run != nil && !keep {
			_ = run.Close()
		}
	}()
	cmd := native.Command(path, args...)
	if run != nil {
		cmd.Env = run.env
	}
	if wait != nil {
		return AppState{}, wait(cmd)
	}
	if err := cmd.Start(); err != nil {
		return AppState{}, fmt.Errorf("app_launch_failed: %w", err)
	}
	state := AppState{AppID: l.Info().ID, Phase: "running", PID: cmd.Process.Pid}
	state.Mode = "local"
	l.set(state)
	l.core.log.Info("native app started", "app_id", state.AppID, "pid", state.PID)
	keep = true
	go func() {
		_ = cmd.Wait()
		if run != nil {
			_ = run.Close()
		}
		l.set(AppState{})
	}()
	return state, nil
}

// The caller owns cancellation. No keyring or server request is made while
// polling the child. A handoff to another Electron process is rechecked.
func (l *Launcher) Watch(ctx context.Context, changed func(AppState)) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	var prev AppState
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-l.updates:
		}
		if next := l.State(); next != prev && ctx.Err() == nil {
			prev = next
			changed(next)
		}
	}
}
