package daemon

import (
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *Daemon) runProject(run model.Run) (model.Project, error) {
	stored, err := d.store.GetProject(run.Project)
	project, ok := run.RepoProject()
	if !ok {
		if err != nil {
			return model.Project{}, fmt.Errorf("load project: %w", err)
		}
		return stored, nil
	}
	if err == nil {
		project.Sources = stored.Sources
		project.HostPaths = stored.HostPaths
	}
	return project, nil
}

func (d *Daemon) chosenHookPrompts(run model.Run) model.HookPrompts {
	var out model.HookPrompts
	if strings.TrimSpace(run.DesignHook) != "" {
		if hook, ok := d.cfg.FindDesignHook(run.DesignHook); ok {
			out.Design = &model.HookPrompt{Name: hook.Name, Label: hook.Label, Prompt: hook.Prompt}
		}
	}
	if run.Task.Delivers() {
		if hook, ok := d.cfg.FindReviewHook(d.cfg.RunDelivery(run).Review); ok {
			out.Review = &model.HookPrompt{Name: hook.Name, Label: hook.Label, Prompt: hook.Prompt}
		}
	}
	return out
}

func withHookPrompt(hooks []config.HookConfig, chosen *model.HookPrompt) []config.HookConfig {
	if chosen == nil {
		return hooks
	}
	return append([]config.HookConfig{{Name: chosen.Name, Label: chosen.Label, Prompt: chosen.Prompt}}, hooks...)
}
