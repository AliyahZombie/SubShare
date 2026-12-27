package clienttest

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/AliyahZombie/SubShare/internal/core/targets"
)

// Executable provides deterministic metadata without inspecting an installed
// app. Only tests that pass their own test binary as Path can start a process.
type Executable struct {
	Kind       string
	Path       string
	PIDs       []int
	Detections atomic.Int32
}

func (e *Executable) Detect(_ context.Context, configured string) targets.TargetStatus {
	e.Detections.Add(1)
	return targets.TargetStatus{
		Kind: e.Kind, Installed: true, Status: "ready", ConfiguredPath: configured,
		ResolvedPath: configured, Version: "test", Compatible: "known",
	}
}
func (e *Executable) Validate(_ context.Context, path string) targets.TargetValidation {
	return targets.TargetValidation{Kind: e.Kind, InputPath: path, ResolvedPath: path, Valid: path != "invalid"}
}
func (e *Executable) Resolve(_ string) (string, error) {
	if e.Path == "" {
		return "", fmt.Errorf("fixture_no_launch: no test executable for %s", e.Kind)
	}
	return e.Path, nil
}
func (e *Executable) RunningPIDs() []int { return e.PIDs }
