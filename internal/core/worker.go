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
	"strings"
	"time"
)

const WorkerArgument = "--subshare-native-session"

type workerRequest struct {
	StateDir    string     `json:"state_dir"`
	Kind        ClientKind `json:"kind"`
	Application string     `json:"application"`
	Revision    string     `json:"revision"`
	Args        []string   `json:"args"`
}
type workerReply struct {
	State AppState `json:"state"`
	Error string   `json:"error,omitempty"`
}

// RunWorker is an internal entry shared by both executables, before Cobra or
// Wails initialization. No CLI binary or permanently installed daemon is used.
func RunWorker(args []string, in io.Reader, out io.Writer) (bool, int) {
	return runWorker(args, in, out, Open)
}

func runWorker(args []string, in io.Reader, out io.Writer, open func(Options) (*Core, error)) (bool, int) {
	if len(args) != 1 || args[0] != WorkerArgument {
		return false, 0
	}
	reply := func(s AppState, err error) {
		code := ""
		if err != nil {
			code, _, _ = strings.Cut(err.Error(), ":")
		}
		_ = json.NewEncoder(out).Encode(workerReply{State: s, Error: code})
	}
	var req workerRequest
	if json.NewDecoder(io.LimitReader(in, 128<<10)).Decode(&req) != nil ||
		!filepath.IsAbs(req.StateDir) || req.Revision == "" {
		reply(AppState{}, errors.New("native_worker_request: invalid native launch request"))
		return true, 1
	}
	c, err := open(Options{StateDir: req.StateDir, Kind: req.Kind})
	if err != nil {
		reply(AppState{}, err)
		return true, 1
	}
	defer c.Close()
	l, err := c.Launcher(req.Application)
	if err != nil {
		reply(AppState{}, err)
		return true, 1
	}
	p, _, err := c.launchSelection(req.Revision)
	if err != nil || p.Active == Local {
		reply(AppState{}, errors.New("native_worker_selection: selected native server is no longer available"))
		return true, 1
	}
	ready := false
	_, err = l.startSelected(context.Background(), req.Args, func(cmd *exec.Cmd) error {
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("native_worker_start: cannot start native application: %w", err)
		}
		state := AppState{AppID: req.Application, Phase: "running", PID: cmd.Process.Pid, Mode: "server"}
		state.Profile = p.Active
		publish := func() error {
			if l.gateway != nil {
				state.Requests = l.gateway.requests.Load()
				state.LastStatus = int(l.gateway.lastStatus.Load())
			}
			b, e := json.Marshal(state)
			if e != nil {
				return e
			}
			unlock, e := c.dir.Lock()
			if e != nil {
				return e
			}
			defer unlock()
			return c.dir.Write("app-"+req.Application+"-session.json", b)
		}
		if e := publish(); e != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return e
		}
		defer c.dir.Root.Remove("app-" + req.Application + "-session.json")
		ready = true
		reply(state, nil)
		exited := make(chan struct{})
		go func() { _ = cmd.Wait(); close(exited) }()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
	wait:
		for {
			select {
			case <-exited:
				break wait
			case <-ticker.C:
				_ = publish()
			}
		}
		// Electron may hand control to another root process. Keep the proxy
		// and journal until the last native root process leaves.
		for len(l.target.RunningAppPIDs()) > 0 {
			time.Sleep(time.Second)
			_ = publish()
		}
		return nil
	}, req.Revision)
	if !ready {
		reply(AppState{}, err)
	}
	if err != nil {
		return true, 1
	}
	return true, 0
}

func (l *Launcher) launchWorker(ctx context.Context, args []string, revision string) (AppState, error) {
	exe, err := os.Executable()
	if err != nil {
		return AppState{}, err
	}
	cmd := exec.Command(exe, WorkerArgument)
	configureWorker(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return AppState{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return AppState{}, err
	}
	cmd.Stderr = io.Discard
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return AppState{}, err
	}
	request := workerRequest{StateDir: l.core.dir.Path, Kind: l.core.kind, Application: l.Info().ID, Revision: revision, Args: args}
	if err = json.NewEncoder(in).Encode(request); err != nil {
		in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		out.Close()
		return AppState{}, err
	}
	in.Close()
	response := make(chan workerReply, 1)
	go func() {
		var r workerReply
		if json.NewDecoder(io.LimitReader(out, 8192)).Decode(&r) != nil {
			r.Error = "native_worker_failed"
		}
		response <- r
	}()
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	var result workerReply
	select {
	case result = <-response:
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		out.Close()
		return AppState{}, ctx.Err()
	case <-timer.C:
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		out.Close()
		return AppState{}, errors.New("native_worker_timeout: native startup did not finish in time")
	}
	out.Close()
	if result.Error != "" {
		_ = cmd.Wait()
		return AppState{}, fmt.Errorf("%s: native session could not start", result.Error)
	}
	if result.State.AppID != l.Info().ID || result.State.Phase != "running" || result.State.Mode != "server" || result.State.PID < 1 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return AppState{}, errors.New("native_worker_reply: invalid native session startup reply")
	}
	l.set(result.State)
	go func() { _ = cmd.Wait(); l.set(AppState{}) }()
	return result.State, nil
}
