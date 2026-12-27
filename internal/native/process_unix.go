//go:build unix

package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"
)

func run(ctx context.Context, cmd *exec.Cmd, input *os.File, out, errout io.Writer, groupSignals bool) (int, error) {
	terminal := term.IsTerminal(int(input.Fd()))
	var master *os.File
	var old *term.State
	var e error
	if terminal {
		attr := &syscall.SysProcAttr{}
		setPdeathsig(attr)
		cmd.SysProcAttr = attr
		cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
		size, _ := pty.GetsizeFull(input)
		master, e = pty.StartWithSize(cmd, size)
		if e != nil {
			return 1, fmt.Errorf("%w: start PTY for %q failed: %v", ErrNative, cmd.Path, e)
		}
		defer master.Close()
		old, e = term.MakeRaw(int(input.Fd()))
		if e != nil {
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			cmd.Wait()
			return 1, fmt.Errorf("%w: switch terminal stdin to raw mode for %q failed: %v", ErrNative, cmd.Path, e)
		}
		defer term.Restore(int(input.Fd()), old)
	} else {
		cmd.Stdin = input
		cmd.Stdout = out
		cmd.Stderr = errout
		attr := &syscall.SysProcAttr{Setpgid: true}
		setPdeathsig(attr)
		cmd.SysProcAttr = attr
		if e = cmd.Start(); e != nil {
			return 1, fmt.Errorf("%w: start native command %q failed: %v", ErrNative, cmd.Path, e)
		}
	}
	forward := func(sig syscall.Signal) {
		if groupSignals {
			syscall.Kill(-cmd.Process.Pid, sig)
		} else {
			cmd.Process.Signal(sig)
		}
	}
	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGWINCH)
	defer signal.Stop(sigs)
	done := make(chan struct{})
	var monitor sync.WaitGroup
	monitor.Add(1)
	go func() {
		defer monitor.Done()
		var timer <-chan time.Time
		var killTimer *time.Timer
		defer func() {
			if killTimer != nil {
				killTimer.Stop()
			}
		}()
		cancelled := ctx.Done()
		for {
			select {
			case <-done:
				return
			case <-cancelled:
				forward(syscall.SIGTERM)
				killTimer = time.NewTimer(2 * time.Second)
				timer = killTimer.C
				cancelled = nil
			case <-timer:
				syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				timer = nil
			case s := <-sigs:
				if s == syscall.SIGWINCH {
					if master != nil {
						pty.InheritSize(input, master)
					}
				} else {
					forward(s.(syscall.Signal))
				}
			}
		}
	}()
	var outputDone chan struct{}
	stopCopy := make(chan struct{})
	inputDone := make(chan struct{})
	if terminal {
		outputDone = make(chan struct{})
		go func() { io.Copy(out, master); close(outputDone) }()
		go func() { defer close(inputDone); copyTerminalInput(input, master, stopCopy) }()
	}
	e = cmd.Wait()
	close(stopCopy)
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	close(done)
	monitor.Wait()
	if terminal {
		<-inputDone
		select {
		case <-outputDone:
		case <-time.After(time.Second):
			master.Close()
			<-outputDone
		}
	}
	if e == nil {
		return 0, nil
	}
	var exit *exec.ExitError
	if errors.As(e, &exit) {
		if s, ok := exit.Sys().(syscall.WaitStatus); ok && s.Signaled() {
			return 128 + int(s.Signal()), nil
		}
		return exit.ExitCode(), nil
	}
	return 1, fmt.Errorf("%w: waiting on native process %q failed: %v", ErrNative, cmd.Path, e)
}
