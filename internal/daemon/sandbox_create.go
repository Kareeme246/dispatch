package daemon

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	lavishHook      = "lavish-axi"
	writtenPlanHook = "native-plan"
)

var githubName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func (d *Daemon) sandboxForNewRun(project model.Project, req *model.DispatchRequest) (model.RunSandbox, error) {
	settings, err := d.sandboxSettings()
	if err != nil {
		return model.RunSandbox{}, fmt.Errorf("the run was not started, because it is not known whether it needs a sandbox: %w", err)
	}
	provider := settings.Provider
	if project.SandboxProvider != "" {
		override, err := model.ParseSandboxProvider(string(project.SandboxProvider))
		if err != nil {
			return model.RunSandbox{}, fmt.Errorf("project %s has an invalid sandbox provider: %w", project.Name, err)
		}
		if override == model.SandboxNone && provider != model.SandboxNone {
			return model.RunSandbox{}, fmt.Errorf("project %s cannot disable sandboxing while sandbox.provider is %s", project.Name, provider)
		}
		if override != model.SandboxNone {
			provider = override
		}
	}
	chosen := model.RunSandbox{Provider: provider}
	switch provider {
	case model.SandboxNone:
		return chosen, nil
	case model.SandboxDocker, model.SandboxOpenShell, model.SandboxTart:
	default:
		return model.RunSandbox{}, fmt.Errorf("unknown sandbox provider %q", provider)
	}
	if _, err := d.harnesses.SandboxAgent(req.Harness); err != nil {
		return model.RunSandbox{}, err
	}
	if err := sandboxRepo(project); err != nil {
		return model.RunSandbox{}, err
	}
	return chosen, nil
}

func sandboxRepo(project model.Project) error {
	if !strings.EqualFold(strings.TrimSpace(project.GitHost), "github.com") {
		return fmt.Errorf("a sandboxed run needs a repository on github.com, and %s is on %q", project.Name, project.GitHost)
	}
	for _, part := range []string{project.Owner, project.Repo} {
		if !githubName.MatchString(part) || part == "." || part == ".." {
			return fmt.Errorf("%q is not a GitHub repository name", project.Owner+"/"+project.Repo)
		}
	}
	return nil
}
