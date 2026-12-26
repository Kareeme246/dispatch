package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/execx"
)

const RepoSlug = "Kareeme246/dispatch"

type ToolSpec struct {
	Name        string   `json:"name"`
	Role        string   `json:"role"`
	Required    bool     `json:"required"`
	Description string   `json:"description"`
	InstallCmd  []string `json:"install_cmd,omitempty"`
	UpdateCmd   []string `json:"update_cmd,omitempty"`
	ManualURL   string   `json:"manual_url,omitempty"`
}

type ToolStatus struct {
	ToolSpec
	Installed  bool   `json:"installed"`
	Path       string `json:"path,omitempty"`
	CanInstall bool   `json:"can_install"`
	CanUpdate  bool   `json:"can_update"`
}

type ActionResult struct {
	Name    string `json:"name"`
	Action  string `json:"action"`
	OK      bool   `json:"ok"`
	Output  string `json:"output,omitempty"`
	Error   string `json:"error,omitempty"`
	Command string `json:"command,omitempty"`
}

type SelfUpdateResult struct {
	CurrentVersion string        `json:"current_version"`
	LatestVersion  string        `json:"latest_version,omitempty"`
	ReleaseURL     string        `json:"release_url,omitempty"`
	UpdateAvail    bool          `json:"update_available"`
	Updated        bool          `json:"updated"`
	InstallMethod  InstallMethod `json:"install_method,omitempty"`
	CanSelfUpdate  bool          `json:"can_self_update"`
	UpdateCommand  string        `json:"update_command,omitempty"`
	Method         string        `json:"method,omitempty"`
	Output         string        `json:"output,omitempty"`
	BinaryPath     string        `json:"binary_path,omitempty"`
}

type Manager struct {
	runner       execx.Runner
	detectOptsFn func(currentVersion string) DetectOptions
}

func NewManager(runner execx.Runner) *Manager {
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	return &Manager{runner: runner}
}

func Catalog() []ToolSpec {
	return []ToolSpec{
		{
			Name:        "rex",
			Role:        "both",
			Required:    true,
			Description: "Terminal multiplexer & remote execution server (OSC 7501 + port proxy)",
			ManualURL:   "https://www.superlogical.com/rex",
		},
		{
			Name:        "treehouse",
			Role:        "both",
			Required:    true,
			Description: "Pre-warmed git worktree pool for isolated parallel agents",
			InstallCmd:  []string{"sh", "-c", "curl -fsSL https://raw.githubusercontent.com/kunchenguid/treehouse/main/install.sh | sh"},
			UpdateCmd:   []string{"treehouse", "update"},
			ManualURL:   "https://github.com/kunchenguid/treehouse",
		},
		{
			Name:        "gh-axi",
			Role:        "both",
			Required:    true,
			Description: "AXI wrapper around GitHub CLI for public & private repo issues and PRs",
			InstallCmd:  []string{"npm", "install", "-g", "gh-axi"},
			UpdateCmd:   []string{"gh-axi", "update"},
			ManualURL:   "https://github.com/kunchenguid/gh-axi",
		},
		{
			Name:        "resource-monitor-axi",
			Role:        "orchestrator",
			Required:    false,
			Description: "Orchestrator-only agentless SSH capacity monitor for host gating",
			InstallCmd:  []string{"npm", "install", "-g", "resource-monitor-axi"},
			UpdateCmd:   []string{"resource-monitor-axi", "update"},
		},
		{
			Name:        "lavish-axi",
			Role:        "both",
			Required:    false,
			Description: "Interactive HTML design review boards for design tasks",
			InstallCmd:  []string{"npm", "install", "-g", "lavish-axi"},
			UpdateCmd:   []string{"npm", "install", "-g", "lavish-axi@latest"},
			ManualURL:   "https://github.com/kunchenguid/lavish-axi",
		},
		{
			Name:        "no-mistakes",
			Role:        "both",
			Required:    false,
			Description: "Adversarial review, test, lint, and PR validation pipeline",
			InstallCmd:  []string{"go", "install", "github.com/kunchenguid/no-mistakes/cmd/no-mistakes@latest"},
			UpdateCmd:   []string{"no-mistakes", "update"},
			ManualURL:   "https://github.com/kunchenguid/no-mistakes",
		},
	}
}

func FindSpec(name string) (ToolSpec, bool) {
	needle := strings.ToLower(strings.TrimSpace(name))
	for _, spec := range Catalog() {
		if strings.ToLower(spec.Name) == needle {
			return spec, true
		}
	}
	return ToolSpec{}, false
}

func (m *Manager) CheckAll() []ToolStatus {
	specs := Catalog()
	out := make([]ToolStatus, 0, len(specs))
	for _, spec := range specs {
		p, err := m.runner.LookPath(spec.Name)
		installed := err == nil && strings.TrimSpace(p) != ""
		out = append(out, ToolStatus{
			ToolSpec:   spec,
			Installed:  installed,
			Path:       strings.TrimSpace(p),
			CanInstall: len(spec.InstallCmd) > 0,
			CanUpdate:  len(spec.UpdateCmd) > 0,
		})
	}
	return out
}

func (m *Manager) Install(ctx context.Context, name string) ActionResult {
	spec, ok := FindSpec(name)
	if !ok {
		return ActionResult{
			Name:   name,
			Action: "install",
			OK:     false,
			Error:  fmt.Sprintf("unknown tool %q", name),
		}
	}
	if len(spec.InstallCmd) == 0 {
		msg := "manual install required"
		if spec.ManualURL != "" {
			msg = fmt.Sprintf("install manually from %s", spec.ManualURL)
		}
		return ActionResult{
			Name:   spec.Name,
			Action: "install",
			OK:     false,
			Error:  msg,
		}
	}
	return m.runToolCmd(ctx, spec.Name, "install", spec.InstallCmd)
}

func (m *Manager) Update(ctx context.Context, name string) ActionResult {
	spec, ok := FindSpec(name)
	if !ok {
		return ActionResult{
			Name:   name,
			Action: "update",
			OK:     false,
			Error:  fmt.Sprintf("unknown tool %q", name),
		}
	}
	if len(spec.UpdateCmd) == 0 {
		msg := "manual update required"
		if spec.ManualURL != "" {
			msg = fmt.Sprintf("update from %s", spec.ManualURL)
		}
		return ActionResult{
			Name:   spec.Name,
			Action: "update",
			OK:     false,
			Error:  msg,
		}
	}
	if _, err := m.runner.LookPath(spec.Name); err != nil {
		if len(spec.InstallCmd) > 0 {
			return m.runToolCmd(ctx, spec.Name, "install", spec.InstallCmd)
		}
		return ActionResult{
			Name:   spec.Name,
			Action: "update",
			OK:     false,
			Error:  fmt.Sprintf("%s is not installed", spec.Name),
		}
	}
	return m.runToolCmd(ctx, spec.Name, "update", spec.UpdateCmd)
}

func (m *Manager) InstallMissing(ctx context.Context) []ActionResult {
	statuses := m.CheckAll()
	results := make([]ActionResult, 0)
	for _, st := range statuses {
		if st.Installed || !st.CanInstall {
			continue
		}
		results = append(results, m.Install(ctx, st.Name))
	}
	return results
}

func (m *Manager) UpdateInstalled(ctx context.Context) []ActionResult {
	statuses := m.CheckAll()
	results := make([]ActionResult, 0)
	for _, st := range statuses {
		if !st.Installed || !st.CanUpdate {
			continue
		}
		results = append(results, m.Update(ctx, st.Name))
	}
	return results
}

func (m *Manager) runToolCmd(ctx context.Context, name string, action string, argv []string) ActionResult {
	cmdText := strings.Join(argv, " ")
	stdout, stderr, err := m.runner.Run(ctx, "", argv[0], argv[1:]...)
	if err != nil {
		return ActionResult{
			Name:    name,
			Action:  action,
			OK:      false,
			Command: cmdText,
			Error:   compactError(stderr, err),
			Output:  compactOutput(stdout, stderr),
		}
	}
	return ActionResult{
		Name:    name,
		Action:  action,
		OK:      true,
		Command: cmdText,
		Output:  compactOutput(stdout, stderr),
	}
}

func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	return v
}

func compactOutput(stdout []byte, stderr []byte) string {
	s := strings.TrimSpace(string(stdout))
	if s == "" {
		s = strings.TrimSpace(string(stderr))
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 4 {
		lines = lines[len(lines)-4:]
	}
	return strings.TrimSpace(strings.Join(lines, " | "))
}

func compactError(stderr []byte, err error) string {
	s := strings.TrimSpace(string(stderr))
	if s != "" {
		if idx := strings.IndexByte(s, '\n'); idx >= 0 {
			return strings.TrimSpace(s[:idx])
		}
		return s
	}
	return err.Error()
}
