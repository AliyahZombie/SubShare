package native

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
)

type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		return 0, fmt.Errorf("native_output_limit: process output exceeded %d-byte capture buffer", b.limit)
	}
	return b.Buffer.Write(p)
}

// Run preserves ordinary pipe I/O. On Unix a real terminal uses a private PTY,
// forwards window changes and signals, then restores termios and reaps the process group.
func Run(ctx context.Context, cmd *exec.Cmd, input *os.File, out, errout io.Writer) (int, error) {
	return run(ctx, cmd, input, out, errout, true)
}

// RunApp lets Electron shut down its language server before reaping the group.
func RunApp(ctx context.Context, cmd *exec.Cmd, input *os.File, out, errout io.Writer) (int, error) {
	return run(ctx, cmd, input, out, errout, false)
}
