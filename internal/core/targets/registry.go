package targets

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/privatefs"
)

// Executable is implemented separately for each supported form of an app.
// Resolve returns a validated executable, never a shell command. Desktop
// detection must inspect metadata only, without invoking another executable.
type Executable interface {
	Detect(ctx context.Context, configuredPath string) TargetStatus
	Validate(ctx context.Context, path string) TargetValidation
	Resolve(configuredPath string) (string, error)
}

type DesktopExecutable interface {
	Executable
	RunningPIDs() []int
}

// Adapter is registered by compiled Go code. A nil capability is unavailable.
type Adapter struct {
	ID, Name string
	CLI      Executable
	Desktop  DesktopExecutable
}

// Info is safe to pass to a client. It never includes executable paths.
type Info struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	CLI     bool   `json:"cli"`
	Desktop bool   `json:"desktop"`
}

type Target struct {
	dir     *privatefs.Dir
	adapter Adapter
}

func (t *Target) Info() Info {
	a := t.adapter
	return Info{ID: a.ID, Name: a.Name, CLI: a.CLI != nil, Desktop: a.Desktop != nil}
}

// Registry is immutable after construction. Keep display order independent
// of the order in which maps happen to be iterated.
type Registry struct {
	ordered []*Target
	byID    map[string]*Target
}

var validID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)

func NewRegistry(dir *privatefs.Dir, adapters ...Adapter) (*Registry, error) {
	if len(adapters) == 0 {
		return nil, errors.New("empty_app_registry: register at least one local application")
	}
	r := &Registry{byID: make(map[string]*Target, len(adapters))}
	for _, a := range adapters {
		if !validID.MatchString(a.ID) || strings.TrimSpace(a.Name) == "" || (a.CLI == nil && a.Desktop == nil) {
			return nil, fmt.Errorf("invalid_app: invalid local application registration %q", a.ID)
		}
		if _, ok := r.byID[a.ID]; ok {
			return nil, fmt.Errorf("duplicate_app: local application %q already registered", a.ID)
		}
		t := &Target{dir: dir, adapter: a}
		r.ordered = append(r.ordered, t)
		r.byID[a.ID] = t
	}
	return r, nil
}

// Default is the first application in the compiled catalog. Only use it
// when the user has not explicitly requested an ID.
func (r *Registry) Default() *Target { return r.ordered[0] }

func (r *Registry) List() []Info {
	out := make([]Info, 0, len(r.ordered))
	for _, t := range r.ordered {
		out = append(out, t.Info())
	}
	return out
}

func (r *Registry) Get(id string) (*Target, error) {
	if t := r.byID[id]; t != nil {
		return t, nil
	}
	return nil, fmt.Errorf("unknown_app: local application %q is not registered", id)
}

func (t *Target) executable(kind string) (Executable, error) {
	switch kind {
	case TargetKindCLI:
		if t.adapter.CLI != nil {
			return t.adapter.CLI, nil
		}
	case TargetKindApp:
		if t.adapter.Desktop != nil {
			return t.adapter.Desktop, nil
		}
	default:
		return nil, fmt.Errorf("invalid_target_kind: unsupported executable type %q", kind)
	}
	return nil, fmt.Errorf("unsupported_target: %s has no %s executable", t.adapter.ID, kind)
}

func (t *Target) Resolve(kind string) (string, error) {
	exe, err := t.executable(kind)
	if err != nil {
		return "", err
	}
	cfg, err := t.LoadConfig()
	if err != nil {
		return "", err
	}
	if kind == TargetKindCLI {
		return exe.Resolve(cfg.CLIPath)
	}
	return exe.Resolve(cfg.AppPath)
}

func (t *Target) RunningAppPIDs() []int {
	if t.adapter.Desktop == nil {
		return nil
	}
	return t.adapter.Desktop.RunningPIDs()
}

// DetectApp is the only discovery operation needed by the desktop.
func (t *Target) DetectApp(ctx context.Context) (TargetStatus, error) {
	exe, err := t.executable(TargetKindApp)
	if err != nil {
		return TargetStatus{}, err
	}
	cfg, err := t.LoadConfig()
	if err != nil {
		return TargetStatus{}, err
	}
	return exe.Detect(ctx, cfg.AppPath), nil
}

func (t *Target) DetectTargets(ctx context.Context) (TargetsReport, error) {
	cfg, err := t.LoadConfig()
	if err != nil {
		return TargetsReport{}, err
	}
	report := TargetsReport{Application: t.Info(), Platform: runtime.GOOS + "/" + runtime.GOARCH}
	if exe := t.adapter.CLI; exe != nil {
		st := exe.Detect(ctx, cfg.CLIPath)
		report.CLI = &st
	}
	if exe := t.adapter.Desktop; exe != nil {
		st := exe.Detect(ctx, cfg.AppPath)
		report.App = &st
		report.AppRunningPIDs = exe.RunningPIDs()
		report.AppRunning = len(report.AppRunningPIDs) > 0
	}
	return report, nil
}
