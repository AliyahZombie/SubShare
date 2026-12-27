//go:build !windows

package native

import (
	"context"
	"os/exec"
)

// Command creates a command for a native target. Unix targets are executable
// files, so Go can launch them directly.
func Command(path string, args ...string) *exec.Cmd {
	return exec.Command(path, args...)
}

func CommandContext(ctx context.Context, path string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, path, args...)
}
