// Package targets describes locally installed applications. Adapters have no
// access to SubShare profiles, credentials, or the selected server.
package targets

const (
	TargetKindCLI = "cli"
	TargetKindApp = "app"
)

type TargetCandidate struct {
	Path         string `json:"path"`
	ResolvedPath string `json:"resolved_path"`
	Version      string `json:"version,omitempty"`
	Compatible   string `json:"compatible"`
	Source       string `json:"source"`
}

type TargetStatus struct {
	Kind           string            `json:"kind"`
	Installed      bool              `json:"installed"`
	Status         string            `json:"status"`
	Source         string            `json:"source"`
	EnvOverride    string            `json:"env_override,omitempty"`
	ConfiguredPath string            `json:"configured_path,omitempty"`
	ResolvedPath   string            `json:"resolved_path,omitempty"`
	Version        string            `json:"version,omitempty"`
	Compatible     string            `json:"compatible"`
	KnownVersions  string            `json:"known_versions"`
	Candidates     []TargetCandidate `json:"candidates"`
	ErrorCode      string            `json:"error_code,omitempty"`
	ErrorDetail    string            `json:"error_detail,omitempty"`
}

type TargetsReport struct {
	Application    Info          `json:"application"`
	Platform       string        `json:"platform"`
	CLI            *TargetStatus `json:"cli,omitempty"`
	App            *TargetStatus `json:"app,omitempty"`
	AppRunning     bool          `json:"app_running"`
	AppRunningPIDs []int         `json:"app_running_pids,omitempty"`
}

type TargetValidation struct {
	Kind         string `json:"kind"`
	Valid        bool   `json:"valid"`
	InputPath    string `json:"input_path"`
	ResolvedPath string `json:"resolved_path,omitempty"`
	Version      string `json:"version,omitempty"`
	Compatible   string `json:"compatible"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorDetail  string `json:"error_detail,omitempty"`
}
