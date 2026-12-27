// Package core owns user-level state and typed SubShare operations. It has no
// dependency on a UI or command parser. Per-run gateway sessions are shared by
// both clients and hosted in an independent worker when the app is detached.
package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/buildinfo"
	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/core/targets/antigravity"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"github.com/zalando/go-keyring"
	"gopkg.in/natefinch/lumberjack.v2"
)

type ClientKind string

const (
	CLI     ClientKind = "cli"
	Desktop ClientKind = "desktop"
)

// Vault lets tests use an isolated in-memory implementation. The default never
// falls back to a plaintext key file on hosts without a keychain.
type Vault interface {
	Get(service, account string) (string, error)
	Set(service, account, secret string) error
	Delete(service, account string) error
}
type systemVault struct{}

func (systemVault) Get(s, a string) (string, error) { return keyring.Get(s, a) }
func (systemVault) Set(s, a, v string) error        { return keyring.Set(s, a, v) }
func (systemVault) Delete(s, a string) error        { return keyring.Delete(s, a) }

type Options struct {
	StateDir string
	Kind     ClientKind
	Vault    Vault
	// Applications replaces the built-in catalog when non-nil.
	Applications []targets.Adapter
}

type Core struct {
	dir       *privatefs.Dir
	kind      ClientKind
	service   string
	vault     Vault
	http      *http.Client
	log       *slog.Logger
	logFile   io.Closer
	Targets   *targets.Registry
	launchers map[string]*Launcher
}

func Open(opts Options) (*Core, error) {
	if opts.Kind != CLI && opts.Kind != Desktop {
		return nil, errors.New("client_kind: specify cli or desktop")
	}
	path := opts.StateDir
	if path == "" {
		path = os.Getenv("SUBSHARE_STATE_DIR")
	}
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, ".subshare")
	}
	dir, err := privatefs.Open(path)
	if err != nil {
		return nil, err
	}
	if opts.Vault == nil {
		opts.Vault = systemVault{}
	}
	canonical, err := filepath.EvalSymlinks(dir.Path)
	if err != nil {
		dir.Close()
		return nil, err
	}
	if runtime.GOOS == "windows" {
		canonical = strings.ToLower(canonical)
	}
	if opts.Applications == nil {
		opts.Applications = []targets.Adapter{antigravity.Application(dir.Path)}
	}
	registry, err := targets.NewRegistry(dir, opts.Applications...)
	if err != nil {
		dir.Close()
		return nil, err
	}
	digest := sha256.Sum256([]byte(canonical))
	logFile := &lumberjack.Logger{Filename: filepath.Join(dir.Path, string(opts.Kind)+".log"), MaxSize: 2, MaxBackups: 2, MaxAge: 7}
	c := &Core{
		dir: dir, kind: opts.Kind, vault: opts.Vault, http: newHTTPClient(),
		service: "SubShare-" + hex.EncodeToString(digest[:12]),
		Targets: registry, launchers: make(map[string]*Launcher),
		log: slog.New(slog.NewJSONHandler(logFile, nil)), logFile: logFile,
	}
	for _, app := range registry.List() {
		if app.Desktop {
			target, _ := registry.Get(app.ID)
			c.launchers[app.ID] = &Launcher{core: c, target: target, updates: make(chan struct{}, 1)}
		}
	}
	return c, nil
}
func (c *Core) Close() error {
	c.http.CloseIdleConnections()
	return errors.Join(c.dir.Close(), c.logFile.Close())
}

type Diagnostics struct {
	Version  string     `json:"version"`
	Platform string     `json:"platform"`
	Client   ClientKind `json:"client"`
	StateDir string     `json:"state_dir"`
	Storage  string     `json:"storage"`
}

func (c *Core) Diagnostics() Diagnostics {
	return Diagnostics{
		Version: buildinfo.Version, Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Client: c.kind, StateDir: c.dir.Path, Storage: "system_keyring",
	}
}
