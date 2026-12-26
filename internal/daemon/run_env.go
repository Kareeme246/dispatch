package daemon

import (
	"context"
	"strings"

	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/model"
)

func (d *Daemon) buildRunDispatchEnv(run model.Run, project model.Project, artifactDir, branch, finishScript string) map[string]string {
	env := map[string]string{
		"DISPATCH_RUN_ID":        run.ID,
		"DISPATCH_PROJECT":       run.Project,
		"DISPATCH_TASK":          string(run.Task),
		"DISPATCH_ARTIFACT_DIR":  artifactDir,
		"DISPATCH_DESIGN_HOOK":   run.DesignHook,
		"DISPATCH_DELIVERY_HOOK": run.DeliveryMethod,
		"DISPATCH_BRANCH":        branch,
	}
	if repo := delivery.RepoArg(project); repo != "" {
		env["DISPATCH_REPO"] = repo
	}
	if run.Task.Delivers() {
		chosen := d.cfg.RunDelivery(run)
		env["DISPATCH_REVIEW_HOOK"] = chosen.Review
		env["DISPATCH_MERGE_POLICY"] = string(chosen.Merge)
	}
	if refs := run.IssueRefs(); len(refs) > 0 {
		env["DISPATCH_ISSUES"] = strings.Join(refs, ",")
	}
	if strings.TrimSpace(finishScript) != "" {
		env["DISPATCH_FINISH_SCRIPT"] = finishScript
	}
	if run.SplitReviewBlock {
		env["DISPATCH_SPLIT_REVIEW_BLOCK"] = "1"
	}
	if strings.TrimSpace(run.HarnessSessionID) != "" {
		env["DISPATCH_HARNESS_SESSION_ID"] = strings.TrimSpace(run.HarnessSessionID)
	}
	return env
}

func (d *Daemon) buildResumeDispatchEnv(ctx context.Context, run model.Run, artifactDir string) map[string]string {
	project, _ := d.store.GetProject(run.Project)
	sshTarget, _ := d.hosts.ResolveTarget(d.runHost(run))
	remoteRunDir := ""
	if sshTarget != "" {
		remoteRunDir = "~/.dispatch/runs/" + sanitizeSlug(run.Project) + "/" + run.ID
	}
	finishScript := d.prepareFinishScript(ctx, run, sshTarget, remoteRunDir)
	return d.buildRunDispatchEnv(run, project, artifactDir, run.Branch, finishScript)
}
