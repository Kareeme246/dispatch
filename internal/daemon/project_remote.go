package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/gitinfo"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *Daemon) withCurrentRemote(ctx context.Context, project model.Project) model.Project {
	if strings.TrimSpace(project.RemoteURL) != "" || strings.TrimSpace(project.LocalPath) == "" {
		return project
	}
	info, err := gitinfo.Inspect(ctx, d.runner, project.LocalPath)
	if err != nil || info.Host == "" {
		return project
	}
	project.RemoteURL, project.GitHost, project.Owner, project.Repo = info.RemoteURL, info.Host, info.Owner, info.Repo
	saved, err := d.store.UpsertProject(project)
	if err != nil {
		d.logger.Log(debuglog.Entry{Level: "warn", Component: "dispatch", Action: "project.remote", Error: err.Error(), Details: map[string]any{"project": project.Name}})
		return project
	}
	return saved
}

func cannotClone(project model.Project, alias string) string {
	if strings.TrimSpace(project.RemoteURL) != "" || strings.TrimSpace(project.HostPaths[alias]) != "" {
		return ""
	}
	return fmt.Sprintf("%s has no git remote, so %s cannot clone it", project.Name, alias)
}

func (d *Daemon) checkTargetCanClone(project model.Project, target string) error {
	hc, known := d.hosts.Find(target)
	if !known || !hc.Server {
		return nil
	}
	if why := cannotClone(project, hc.Alias); why != "" {
		return fmt.Errorf("%s. Push it to a remote named origin and dispatch again, or run it on this machine with --host local", why)
	}
	return nil
}
