//go:build unix

package native

import (
	"bytes"
	"context"
	"github.com/creack/pty"
	"golang.org/x/term"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExitCodePipeArguments(t *testing.T) {
	input, e := os.CreateTemp(t.TempDir(), "stdin")
	if e != nil {
		t.Fatal(e)
	}
	defer input.Close()
	input.WriteString("pipe-data\n")
	input.Seek(0, 0)
	cmd := exec.Command("/bin/sh", "-c", `printf '%s\n' "$@"; cat; printf 'separate-error\n' >&2; exit 37`, "fixture", "space argument", "--native-flag", "line\nbreak")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	var out, errout bytes.Buffer
	code, e := Run(context.Background(), cmd, input, &out, &errout)
	if e != nil || code != 37 || out.String() != "space argument\n--native-flag\nline\nbreak\npipe-data\n" || errout.String() != "separate-error\n" {
		t.Fatalf("pipe/argv/exit code=%d err=%v output=%q stderr=%q", code, e, out.String(), errout.String())
	}
}
func TestSignalsRunCleanup(t *testing.T) {
	input, _ := os.Open(os.DevNull)
	defer input.Close()
	dir := t.TempDir()
	cmd := exec.Command("/bin/sh", "-c", `trap 'exit 42' TERM; printf ready > "$1"; while :; do sleep 1; done`, "fixture", filepath.Join(dir, "ready"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var code int
	var runErr error
	go func() { code, runErr = Run(ctx, cmd, input, io.Discard, io.Discard); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, e := os.Stat(filepath.Join(dir, "ready")); e == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("fixture startup")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("cancel did not reap process")
	}
	if runErr != nil || code != 42 {
		t.Fatalf("signal exit=%d error=%v", code, runErr)
	}
}
func TestPTYInputWindowAndRestore(t *testing.T) {
	master, slave, e := pty.Open()
	if e != nil {
		t.Fatal(e)
	}
	defer master.Close()
	defer slave.Close()
	pty.Setsize(slave, &pty.Winsize{Rows: 31, Cols: 91})
	before, e := term.GetState(int(slave.Fd()))
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command("/bin/sh", "-c", `test -t 0 && test -t 1 && test -t 2 || exit 8; stty size; read line; printf 'received:%s\n' "$line"; exit 23`)
	var out bytes.Buffer
	done := make(chan struct{})
	var code int
	go func() { code, e = Run(context.Background(), cmd, slave, &out, io.Discard); close(done) }()
	time.Sleep(100 * time.Millisecond)
	master.Write([]byte("native-tty-input\n"))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("PTY hung")
	}
	after, ae := term.GetState(int(slave.Fd()))
	if e != nil || ae != nil || code != 23 || !strings.Contains(out.String(), "31 91") || !strings.Contains(out.String(), "received:native-tty-input") {
		t.Fatalf("PTY code=%d err=%v output=%q", code, e, out.String())
	}
	if *before != *after {
		t.Fatal("terminal state not restored")
	}
}
