//go:build !linux

package native

// StopHomeProcesses is a no-op on non-Linux hosts; process-group/child cleanup handles lifecycle.
func StopHomeProcesses(_ string) {}
