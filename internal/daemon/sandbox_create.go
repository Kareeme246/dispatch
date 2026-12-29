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
	chosen := model.RunSandbox{Provider: settings.Provider}
	switch settings.Provider {
	case model.SandboxNone:
		return chosen, nil
	case model.SandboxDocker, model.SandboxOpenShell:
	default:
		return model.RunSandbox{}, fmt.Errorf("unknown sandbox provider %q", settings.Provider)
	}
	if _, err := d.harnesses.SandboxAgent(req.Harness); err != nil {
		return model.RunSandbox{}, err
	}
	if err := sandboxRepo(project); err != nil {
		return model.RunSandbox{}, err
	}
	if designs(req.Task) {
		switch strings.TrimSpace(req.DesignHook) {
		case lavishHook:
			return model.RunSandbox{}, fmt.Errorf("a sandboxed run cannot open a Lavish board; use --design-hook %s", writtenPlanHook)
		case "":
			req.DesignHook = writtenPlanHook
		}
	}
	return chosen, nil
}

func designs(task model.TaskType) bool {
	return task == model.TaskDesign || task == model.TaskDesignImplement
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
