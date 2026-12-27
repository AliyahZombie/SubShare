//go:build windows

package native

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Exercise the Windows process implementation without installing a Unix
// shell or assuming that the parent has a console.
func TestWindowsProcessFixture(t *testing.T) {
	if len(os.Args) < 4 || os.Args[2] != "--" {
		return
	}
	switch os.Args[3] {
	case "echo":
		for _, arg := range os.Args[4:] {
			fmt.Fprintln(os.Stdout, arg)
		}
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "separate-error")
		os.Exit(37)
	case "wait":
		if err := os.WriteFile(os.Args[4], []byte("ready"), 0600); err != nil {
			os.Exit(3)
		}
		time.Sleep(15 * time.Second)
		os.Exit(0)
	}
}

func fixtureCommand(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exec.Command(path, append([]string{"-test.run=^TestWindowsProcessFixture$", "--"}, args...)...)
}

func TestExitCodePipeArguments(t *testing.T) {
	input, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if _, err = w.WriteString("pipe-data\n"); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := fixtureCommand(t, "echo", "space argument", "--native-flag", "line\nbreak", "中文")
	var out, stderr bytes.Buffer
	code, err := Run(t.Context(), cmd, input, &out, &stderr)
	if err != nil || code != 37 || out.String() != "space argument\n--native-flag\nline\nbreak\n中文\npipe-data\n" || stderr.String() != "separate-error\n" {
		t.Fatalf("pipe/argv/exit code=%d err=%v output=%q stderr=%q", code, err, out.String(), stderr.String())
	}
}

func TestWindowsCancelReapsForegroundApp(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := fixtureCommand(t, "wait", ready)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	var code int
	var err error
	go func() {
		defer close(done)
		code, err = RunApp(ctx, cmd, nil, io.Discard, io.Discard)
	}()
	deadline := time.After(8 * time.Second)
	for {
		if _, statErr := os.Stat(ready); statErr == nil {
			break
		}
		select {
		case <-done:
			t.Fatalf("child exited before ready: %d, %v", code, err)
		case <-deadline:
			t.Fatal("fixture startup timed out")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
		if err != nil || code == 0 || cmd.ProcessState == nil {
			t.Fatalf("cancel exit=%d err=%v", code, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not reap child")
	}
}
