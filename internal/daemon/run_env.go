package daemon

import (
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
	if specs := run.IssueSpecs(); len(specs) > 0 {
		env["DISPATCH_ISSUES"] = strings.Join(specs, ",")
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

func (d *Daemon) buildResumeDispatchEnv(run model.Run, artifactDir string) map[string]string {
	project, _ := d.runProject(run)
	finishScript := prepareFinishScript(run)
	return d.buildRunDispatchEnv(run, project, artifactDir, run.Branch, finishScript)
}
