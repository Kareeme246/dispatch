package model

import "fmt"

type SandboxProvider string

const (
	SandboxNone      SandboxProvider = "none"
	SandboxDocker    SandboxProvider = "docker"
	SandboxOpenShell SandboxProvider = "openshell"
)

var SandboxProviders = []SandboxProvider{SandboxNone, SandboxDocker, SandboxOpenShell}

type RunSandbox struct {
	Provider SandboxProvider `json:"provider,omitempty"`
}

func ParseSandboxProvider(raw string) (SandboxProvider, error) {
	switch p := SandboxProvider(raw); p {
	case SandboxNone, SandboxDocker, SandboxOpenShell:
		return p, nil
	case "":
		return "", fmt.Errorf("no sandbox provider is named (valid: none, docker, openshell)")
	default:
		return "", fmt.Errorf("unknown sandbox provider %q (valid: none, docker, openshell)", raw)
	}
}

func (r Run) SandboxProvider() (SandboxProvider, error) {
	provider, err := ParseSandboxProvider(string(r.Sandbox.Provider))
	if err != nil {
		return "", fmt.Errorf("run %s: %w", r.ID, err)
	}
	return provider, nil
}

func (r Run) Sandboxed() bool {
	return r.Sandbox.Provider != SandboxNone
}
