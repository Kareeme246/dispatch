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
	SandboxTart      SandboxProvider = "tart"
)

var SandboxProviders = []SandboxProvider{SandboxNone, SandboxDocker, SandboxOpenShell, SandboxTart}

type RunSandbox struct {
	Provider  SandboxProvider `json:"provider,omitempty"`
	Name      string          `json:"name,omitempty"`
	Home      string          `json:"home,omitempty"`
	BoardURL  string          `json:"board_url,omitempty"`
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

type SandboxStatus struct {
	Provider  SandboxProvider  `json:"provider"`
	Problem   string           `json:"problem,omitempty"`
	MaxActive int              `json:"max_active,omitempty"`
	Harnesses []SandboxHarness `json:"harnesses"`
}

type SandboxHarness struct {
	Name    string `json:"name"`
	Problem string `json:"problem,omitempty"`
}

func NewSandboxStatus(provider SandboxProvider, harnesses []SandboxHarness) SandboxStatus {
	status := SandboxStatus{Provider: provider, Harnesses: harnesses}
	if len(harnesses) == 0 {
		status.Problem = "no enabled harness can run in a sandbox"
	}
	for i, h := range harnesses {
		if h.Problem == "" || i > 0 && h.Problem != status.Problem {
			status.Problem = ""
			break
		}
		status.Problem = h.Problem
	}
	return status
}

func (s SandboxStatus) Summary() string {
	if s.Problem != "" {
		return fmt.Sprintf("%s: %s", s.Provider, s.Problem)
	}
	ready := []string{}
	for _, h := range s.Harnesses {
		if h.Problem == "" {
			ready = append(ready, h.Name)
		}
	}
	switch len(ready) {
	case len(s.Harnesses):
		return fmt.Sprintf("%s ready", s.Provider)
	case 0:
		return fmt.Sprintf("%s not ready", s.Provider)
	default:
		return fmt.Sprintf("%s ready for %s", s.Provider, strings.Join(ready, ", "))
	}
}

func SandboxProblem(reported []SandboxStatus, provider SandboxProvider, harness string) string {
	for _, status := range reported {
		if status.Provider != provider {
			continue
		}
		for _, h := range status.Harnesses {
			if h.Name == harness {
				return h.Problem
			}
		}
		return harness + " cannot run in a sandbox there"
	}
	return fmt.Sprintf("%s sandboxes are not set up there", provider)
}

func WithSandboxProblem(reported []SandboxStatus, provider SandboxProvider, harness, problem string) []SandboxStatus {
	changed := []SandboxStatus{}
	for _, status := range reported {
		if status.Provider == provider {
			harnesses := []SandboxHarness{}
			for _, h := range status.Harnesses {
				if h.Name == harness {
					h.Problem = problem
				}
				harnesses = append(harnesses, h)
			}
			maxActive := status.MaxActive
			status = NewSandboxStatus(provider, harnesses)
			status.MaxActive = maxActive
		}
		changed = append(changed, status)
	}
	return changed
}

func (h HostMetrics) SandboxLabel() string {
	labels := []string{}
	for _, status := range h.Sandboxes {
		labels = append(labels, status.Summary())
	}
	if h.SandboxRequired {
		labels = append(labels, "required")
	}
	return strings.Join(labels, " · ")
}

func ParseSandboxProvider(raw string) (SandboxProvider, error) {
	switch p := SandboxProvider(raw); p {
	case SandboxNone, SandboxDocker, SandboxOpenShell, SandboxTart:
		return p, nil
	case "":
		return "", fmt.Errorf("no sandbox provider is named (valid: none, docker, openshell, tart)")
	default:
		return "", fmt.Errorf("unknown sandbox provider %q (valid: none, docker, openshell, tart)", raw)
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
	case SandboxDocker, SandboxOpenShell, SandboxTart:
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
