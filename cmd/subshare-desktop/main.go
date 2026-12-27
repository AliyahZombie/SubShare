package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	assets "github.com/AliyahZombie/SubShare/desktop"
	"github.com/AliyahZombie/SubShare/internal/core"
	"github.com/AliyahZombie/SubShare/internal/desktop"
)

const appID = "io.subshare.desktop"

func init() {
	application.RegisterEvent[core.AppState]("native:state")
}

type host struct {
	app         *application.App
	window      atomic.Pointer[application.WebviewWindow]
	closeToTray atomic.Bool
	stateDir    string
	tray        *application.SystemTray
	english     atomic.Bool
	menuReady   atomic.Bool
}

func (h *host) show() {
	if w := h.window.Load(); w != nil {
		w.Show()
		if w.IsMinimised() {
			w.UnMinimise()
		}
		w.Focus()
	}
}
func (h *host) text(zh, en string) string {
	if h.english.Load() {
		return en
	}
	return zh
}
func (h *host) Configure(p core.Preferences) {
	h.closeToTray.Store(p.CloseToTray)
	english := p.Language == "en"
	if h.english.Swap(english) == english && h.menuReady.Load() {
		return
	}
	m := application.NewMenu()
	m.Add(h.text("打开 SubShare", "Open SubShare")).OnClick(func(*application.Context) { h.show() })
	m.AddSeparator()
	m.Add(h.text("退出", "Quit")).OnClick(func(*application.Context) { h.Quit() })
	h.tray.SetMenu(m)
	h.menuReady.Store(true)
}
func (h *host) PickApp(name string) (string, error) {
	dialog := h.app.Dialog.OpenFile().AttachToWindow(h.window.Load()).SetTitle(h.text("选择 "+name+" 应用", "Choose "+name))
	if runtime.GOOS == "windows" {
		dialog.AddFilter(name, "*.exe")
	}
	return dialog.PromptForSingleSelection()
}
func (h *host) SaveReport() (string, error) {
	return h.app.Dialog.SaveFile().AttachToWindow(h.window.Load()).SetFilename("subshare-diagnostics.json").AddFilter("JSON", "*.json").PromptForSingleSelection()
}
func (h *host) Autostart() (bool, error) { return h.app.Autostart.IsEnabled() }
func (h *host) SetAutostart(enabled bool) error {
	if !enabled {
		return h.app.Autostart.Disable()
	}
	args := []string{"--hidden"}
	// A custom state directory should survive a launch at login.
	if h.stateDir != "" {
		args = append(args, "--state-dir", h.stateDir)
	}
	return h.app.Autostart.EnableWithOptions(application.AutostartOptions{Arguments: args})
}
func (h *host) Quit() {
	h.closeToTray.Store(false)
	h.app.Quit()
}
func main() {
	if handled, code := core.RunWorker(os.Args[1:], os.Stdin, os.Stdout); handled {
		os.Exit(code)
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if _, err := fs.Stat(assets.Frontend, "frontend/dist/index.html"); err != nil && os.Getenv("FRONTEND_DEVSERVER_URL") == "" {
		return errors.New("desktop_assets: build desktop/frontend before compiling SubShare Desktop")
	}
	var dir string
	if i := slices.Index(os.Args, "--state-dir"); i > 0 {
		if i+1 >= len(os.Args) {
			return errors.New("desktop_state: missing --state-dir directory")
		}
		dir = os.Args[i+1]
	}
	c, err := core.Open(core.Options{Kind: core.Desktop, StateDir: dir})
	if err != nil {
		return err
	}
	defer c.Close()
	prefs, err := c.Preferences()
	if err != nil {
		return err
	}
	h := &host{stateDir: c.Diagnostics().StateDir}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id := sha256.Sum256([]byte(c.Diagnostics().StateDir))
	app := application.New(application.Options{
		Name: "SubShare", Description: "SubShare Desktop", Icon: assets.Icon, LogLevel: slog.LevelWarn,
		Services: []application.Service{application.NewService(desktop.New(c, h))},
		Assets:   application.AssetOptions{Handler: application.AssetFileServerFS(assets.Frontend)},
		Mac:      application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:               appID + "." + hex.EncodeToString(id[:8]),
			OnSecondInstanceLaunch: func(_ application.SecondInstanceData) { h.show() },
		},
		OnShutdown: cancel,
	})
	h.app = app
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "SubShare", Width: 1120, Height: 760, MinWidth: 900, MinHeight: 600,
		URL: "/", Hidden: slices.Contains(os.Args, "--hidden"),
		BackgroundColour: application.NewRGB(250, 250, 249),
	})
	h.window.Store(window)
	h.tray = app.SystemTray.New()
	h.tray.SetIcon(assets.Icon)
	h.tray.SetTooltip("SubShare")
	h.tray.OnClick(h.show)
	h.tray.OnRightClick(h.tray.OpenMenu)
	h.Configure(prefs)
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if h.closeToTray.Load() {
			window.Hide()
			e.Cancel()
		}
	})
	go h.watchApplications(ctx, c)
	return app.Run()
}

// Aggregate tray status independently of which application is selected in
// the webview. An idle event from one app must not clear another running app.
func (h *host) watchApplications(ctx context.Context, c *core.Core) {
	events := make(chan core.AppState)
	for _, info := range c.DesktopApplications() {
		launcher, err := c.Launcher(info.ID)
		if err != nil {
			continue
		}
		go launcher.Watch(ctx, func(state core.AppState) {
			select {
			case events <- state:
			case <-ctx.Done():
			}
		})
	}
	running := make(map[string]bool)
	for {
		select {
		case <-ctx.Done():
			return
		case state := <-events:
			h.app.Event.Emit("native:state", state)
			if state.Phase == "running" {
				running[state.AppID] = true
			} else {
				delete(running, state.AppID)
			}
			label := h.text("空闲", "Idle")
			if len(running) > 0 {
				label = h.text("运行中", "Running")
			}
			h.tray.SetTooltip(fmt.Sprintf("SubShare · %s", label))
		}
	}
}
