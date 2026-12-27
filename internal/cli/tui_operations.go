package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/cli/shell"
	"github.com/AliyahZombie/SubShare/internal/core"
	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/native"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
)

// The TUI temporarily yields the terminal to the native CLI, restoring the
// gateway lease and returning to the dashboard even after a nonzero exit.
type tuiCLIExec struct {
	ctx         context.Context
	client      *core.Core
	appID       string
	args        []string
	pauseOnExit bool
	in          io.Reader
	out, stderr io.Writer
}

func (e *tuiCLIExec) SetStdin(r io.Reader)  { e.in = r }
func (e *tuiCLIExec) SetStdout(w io.Writer) { e.out = w }
func (e *tuiCLIExec) SetStderr(w io.Writer) { e.stderr = w }

func (e *tuiCLIExec) Run() (err error) {
	t, err := e.client.Targets.Get(e.appID)
	if err != nil {
		return err
	}
	path, err := t.Resolve(targets.TargetKindCLI)
	if err != nil {
		return err
	}
	lease, err := e.client.PrepareCLI(e.ctx, e.appID)
	if err != nil {
		return err
	}
	if lease != nil {
		defer func() { err = errors.Join(err, lease.Close()) }()
	}
	cmd := native.Command(path, e.args...)
	if lease != nil {
		cmd.Env = lease.Environment()
	}
	in, ok := e.in.(*os.File)
	if !ok {
		return errors.New("native_stdin: a terminal file is required")
	}
	code, runErr := native.Run(e.ctx, cmd, in, e.out, e.stderr)
	if runErr == nil && code != 0 {
		runErr = fmt.Errorf("native_exit: CLI exited with status %d", code)
	}
	if e.pauseOnExit && e.ctx.Err() == nil && tty(in) {
		if runErr != nil {
			fmt.Fprintf(e.stderr, "\n%v\n", runErr)
		}
		fmt.Fprint(e.stderr, "\n按 Enter 返回 SubShare…")
		_, _ = bufio.NewReader(in).ReadString('\n')
	}
	return runErr
}

// splitCLIArgs parses optional CLI arguments entered in the TUI modal,
// supporting single quotes, double quotes, and backslash escapes.
func splitCLIArgs(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var args []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false
	for _, r := range raw {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
			inToken = true
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case quote == '"':
			if r == '\\' {
				escaped = true
			} else if r == '"' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		default:
			switch r {
			case '\\':
				escaped = true
				inToken = true
			case '\'', '"':
				quote = r
				inToken = true
			case ' ', '\t':
				if inToken {
					args = append(args, cur.String())
					cur.Reset()
					inToken = false
				}
			default:
				cur.WriteRune(r)
				inToken = true
			}
		}
	}
	if escaped || quote != 0 {
		return nil, errors.New("invalid_arguments: 参数引号或转义未闭合")
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

func openShimManager(stateDir string) (*shell.Manager, func() error, error) {
	dir, err := privatefs.Open(stateDir)
	if err != nil {
		return nil, nil, err
	}
	return &shell.Manager{Dir: dir}, dir.Close, nil
}

func (m tuiModel) exportReport(ctx context.Context, path string) error {
	// Export only an allowlist matching Desktop. No state paths, servers,
	// usernames, API keys or raw native profile data are exported.
	d := m.client.Diagnostics()
	st := m.data.apps.CLI
	if ctx != nil {
		if t, err := m.client.Targets.Get(m.appID); err == nil {
			if live, err := t.DetectTargets(ctx); err == nil {
				st = live.CLI
			}
		}
	}
	installed := st != nil && st.Installed
	cliStatus := "unavailable"
	cliVersion := ""
	if st != nil {
		cliStatus = st.Status
		cliVersion = st.Version
	}
	report := struct {
		Time         time.Time       `json:"time"`
		Version      string          `json:"version"`
		Platform     string          `json:"platform"`
		Client       core.ClientKind `json:"client"`
		Storage      string          `json:"storage"`
		AppID        string          `json:"app_id"`
		CLIInstalled bool            `json:"cli_installed"`
		CLIStatus    string          `json:"cli_status"`
		CLIVersion   string          `json:"cli_version,omitempty"`
	}{
		Time:         time.Now().UTC(),
		Version:      d.Version,
		Platform:     d.Platform,
		Client:       d.Client,
		Storage:      d.Storage,
		AppID:        m.appID,
		CLIInstalled: installed,
		CLIStatus:    cliStatus,
		CLIVersion:   cliVersion,
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return errors.New("report_exists: 文件已存在，请换一个文件名")
	}
	if err != nil {
		return fmt.Errorf("diagnostic_export: %w", err)
	}
	_, writeErr := f.Write(append(data, '\n'))
	closeErr := f.Close()
	return errors.Join(writeErr, closeErr)
}
