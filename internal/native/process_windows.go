//go:build windows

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
)

func run(ctx context.Context, cmd *exec.Cmd, input *os.File, out, errout io.Writer, _ bool) (int, error) {
	cmd.Stdin = input
	cmd.Stdout = out
	cmd.Stderr = errout
	if e := cmd.Start(); e != nil {
		return 1, fmt.Errorf("%w: start native Windows command %q failed: %v", ErrNative, cmd.Path, e)
	}

	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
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
				_ = cmd.Process.Kill()
				cancelled = nil
			case <-timer:
				_ = cmd.Process.Kill()
				timer = nil
			case <-sigs:
				// Console Ctrl+C is already delivered to attached children; escalate if child hangs.
				if killTimer == nil {
					killTimer = time.NewTimer(5 * time.Second)
					timer = killTimer.C
				}
			}
		}
	}()

	e := cmd.Wait()
	close(done)
	monitor.Wait()

	if e == nil {
		return 0, nil
	}
	var exit *exec.ExitError
	if errors.As(e, &exit) {
		return exit.ExitCode(), nil
	}
	return 1, fmt.Errorf("%w: waiting on native Windows process %q failed: %v", ErrNative, cmd.Path, e)
}
