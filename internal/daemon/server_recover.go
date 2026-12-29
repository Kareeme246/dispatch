package daemon

import (
	"context"
	"slices"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

func (d *Daemon) recoverExistingEnv(ctx context.Context, run *model.Run) (adopted, hasWork bool) {
	branch := strings.TrimSpace(run.Branch)
	if branch == "" {
		branch = buildBranchName(*run)
	}
	run.Branch = branch

	if run.Sandboxed() {
		if name, err := d.sandboxName(*run); err == nil {
			if tool, terr := d.runSandboxTool(*run); terr == nil {
				if list, lerr := tool.List(ctx); lerr == nil {
					if at := slices.IndexFunc(list, func(info sandbox.Info) bool { return info.Name == name }); at >= 0 {
						run.Sandbox.Name = name
						run.Sandbox.Launched = true
						run.Sandbox.Running = list[at].Running
						if run.Sandbox.Running {
							if home, herr := probeSandboxHome(ctx, tool, name); herr == nil {
								run.Sandbox.Home = home
							}
						}
						hasWork = true
					}
				}
			}
		}
	} else if repoPath := worktree.ExpandHome(run.Repo.Path); repoPath != "" {
		if wtPath, err := d.worktree.FindByBranch(ctx, repoPath, branch); err == nil && wtPath != "" {
			run.WorktreePath = wtPath
			now := d.now().UTC()
			run.WorktreeAcquiredAt = &now
			hasWork = true
		}
	}

	if d.rex != nil {
		if sessionID, err := d.rex.FindProjectSession(ctx, "", run.Project); err == nil && sessionID != "" {
			if winID, blkID, uerr := d.findLiveRunWindow(ctx, *run, "", sessionID); uerr == nil && blkID != "" {
				now := d.now().UTC()
				run.Status = model.RunWorking
				run.StatusMsg = d.onHost("running", run.AssignedHost) + " (re-adopted after reset)"
				run.RexSessionID = sessionID
				recordAgentBlock(run, winID, blkID)
				if run.StartedAt == nil {
					run.StartedAt = &now
				}
				run.LastSeenAt = &now
				if run.Sandboxed() {
					if run.Sandbox.Name == "" {
						if name, err := d.sandboxName(*run); err == nil {
							run.Sandbox.Name = name
						}
					}
					run.Sandbox.Launched = true
					run.Sandbox.Running = true
					if run.Sandbox.Home == "" && run.Sandbox.Name != "" {
						if tool, terr := d.runSandboxTool(*run); terr == nil {
							if home, herr := probeSandboxHome(ctx, tool, run.Sandbox.Name); herr == nil {
								run.Sandbox.Home = home
							}
						}
					}
				}
				return true, true
			}
		}
	}

	if hasWork {
		run.StopReason = model.StopReasonProcessCrashed
		run.StatusMsg = "queued (carrying on existing work)"
	}
	return false, hasWork
}

func (d *Daemon) buildRunProvisionCommand(
	ctx context.Context,
	run *model.Run,
	project model.Project,
	artifactDir, branch, finishScript, sysPrompt, taskPrompt string,
) ([]string, error) {
	if run.WorktreePath != "" && run.StopReason != "" {
		d.bindSessionProbe(run, d.probeSessionID(ctx, *run, d.now(), true), d.now())
		dispatchEnv := d.buildRunDispatchEnv(*run, project, artifactDir, branch, finishScript)
		resumeOpts := d.prepareResumePromptFiles(*run)
		resumeOpts.SessionID = strings.TrimSpace(run.HarnessSessionID)
		resumeOpts.LogFile = d.agyLogPathForRun(*run)
		return d.trustedHarnesses(ctx, *run, run.WorktreePath).BuildResumeCommandWithRecovery(run.Harness, run.Model, run.Effort, dispatchEnv, resumeOpts)
	}
	return d.buildRunInteractiveCommand(ctx, run, project, artifactDir, branch, finishScript, sysPrompt, taskPrompt)
}
