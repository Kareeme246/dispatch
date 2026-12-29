package model

import (
	"fmt"
	"strings"
)

type SandboxProvider string

const (
	SandboxNone      SandboxProvider = "none"
	SandboxDocker    SandboxProvider = "docker"
	SandboxOpenShell SandboxProvider = "openshell"
)

var SandboxProviders = []SandboxProvider{SandboxNone, SandboxDocker, SandboxOpenShell}

type RunSandbox struct {
	Provider  SandboxProvider `json:"provider,omitempty"`
	Name      string          `json:"name,omitempty"`
	Home      string          `json:"home,omitempty"`
	Running   bool            `json:"running,omitempty"`
	Launched  bool            `json:"launched,omitempty"`
	Discard   bool            `json:"discard,omitempty"`
	LastCheck *SandboxCheck   `json:"last_check,omitempty"`
}

type SandboxCheck struct {
	Head     string `json:"head"`
	Dirty    bool   `json:"dirty"`
	Unpushed int    `json:"unpushed"`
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

func (r Run) HasWorkspace() bool {
	return strings.TrimSpace(r.WorktreePath) != "" || r.Sandbox.Name != ""
}

func (r Run) WorkspaceKind() string {
	switch r.Sandbox.Provider {
	case SandboxDocker, SandboxOpenShell:
		return "sandbox"
	default:
		return "worktree"
	}
}

func (r Run) WorkspaceLabel() string {
	if r.Sandbox.Name != "" {
		return r.Sandbox.Name
	}
	return strings.TrimSpace(r.WorktreePath)
}

func (r Run) WorkspaceKept() string {
	return r.WorkspaceKind() + " kept"
}

func (r *Run) DropWorkspace() {
	r.WorktreePath = ""
	r.Sandbox = RunSandbox{Provider: r.Sandbox.Provider}
}
