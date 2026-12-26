package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/approval"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
)

const designSummaryFile = "design-summary.md"

type probeKey struct {
	runID string
	name  string
}

type probeResult struct {
	requestID string
	value     bool
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(approval.Sanitize(s)), " ")
}

func setRunActions(run *model.Run, out runProbeOutcome, now time.Time) bool {
	next := model.CarryActionTimes(run.Actions, out.actions, now)
	if model.SameActions(run.Actions, next) && run.BlockedOn == out.state.BlockedOn {
		return false
	}
	run.Actions = next
	run.BlockedOn = out.state.BlockedOn
	return true
}

func (d *Daemon) probeActions(ctx context.Context, run model.Run, rexHost string, state rex.BlockState) (string, []model.RunAction) {
	var actions []model.RunAction
	boardURL := ""
	summaryReady := false
	if isLavishDesignRun(run) {
		boardURL = d.detectLavishBoardURL(ctx, run)
	}
	if boardURL != "" || run.Task == model.TaskDesignImplement {
		summaryReady = d.designSummaryReady(ctx, run, state)
	}

	note := ""
	if state.Status == model.RunBlocked && state.BlockedOn == model.BlockedOnPermission {
		prompt, _, err := d.readPermissionPrompt(ctx, run, rexHost, state)
		if err != nil {
			note = err.Error()
		} else {
			actions = append(actions,
				model.RunAction{Kind: model.ActionApprove, Label: "approve", Pending: true, Prompt: prompt.Text, PromptHash: prompt.Hash},
				model.RunAction{Kind: model.ActionDeny, Label: "deny", Pending: true, PromptHash: prompt.Hash},
			)
		}
	}
	if summaryReady && d.designAwaitsApproval(ctx, run, state) {
		actions = append(actions, model.RunAction{Kind: model.ActionApproveDesign, Label: "approve design", Pending: true})
	}
	if boardURL != "" {
		actions = append(actions, model.RunAction{Kind: model.ActionOpenBoard, Label: "open board", Pending: !summaryReady, URL: boardURL})
	}
	if review, ok := d.reviewAction(ctx, run, rexHost); ok {
		actions = append(actions, review)
	}
	if state.Status == model.RunBlocked || state.Status == model.RunIdle {
		actions = append(actions, model.RunAction{Kind: model.ActionJump, Label: "jump", Pending: true, Note: note})
	}
	return boardURL, actions
}

func (d *Daemon) readPermissionPrompt(ctx context.Context, run model.Run, rexHost string, state rex.BlockState) (approval.Prompt, approval.Profile, error) {
	profile, ok := d.harnesses.ApprovalProfile(run.Harness)
	if !ok {
		return approval.Prompt{}, profile, fmt.Errorf("dispatch cannot answer permission prompts from %s", run.Harness)
	}
	if state.App != profile.App {
		return approval.Prompt{}, profile, fmt.Errorf("the prompt came from %q, not %s", state.App, profile.App)
	}
	screen, err := d.rex.CaptureScreen(ctx, rexHost, run.RexBlockID)
	if err != nil {
		return approval.Prompt{}, profile, fmt.Errorf("could not read the agent's terminal: %w", err)
	}
	prompt, err := profile.Read(screen, state.RequestID)
	return prompt, profile, err
}

func (d *Daemon) reviewAction(ctx context.Context, run model.Run, rexHost string) (model.RunAction, bool) {
	block := strings.TrimSpace(run.ReviewBlockID)
	if block == "" {
		return model.RunAction{}, false
	}
	state, err := d.rex.InspectBlockState(ctx, rexHost, block)
	if err != nil {
		return model.RunAction{}, false
	}
	waiting := state.Reported && state.Status == model.RunBlocked
	return model.RunAction{Kind: model.ActionOpenReview, Label: "open review", Pending: waiting}, true
}

func (d *Daemon) cachedProbe(run model.Run, name string, state rex.BlockState, probe func() (bool, error)) bool {
	key := probeKey{runID: run.ID, name: name}
	d.actions.probeMu.Lock()
	last, seen := d.actions.probes[key]
	d.actions.probeMu.Unlock()
	if state.Status == model.RunWorking || (seen && last.requestID == state.RequestID) {
		return last.value
	}
	value, err := probe()
	if err != nil {
		return false
	}
	d.actions.probeMu.Lock()
	d.actions.probes[key] = probeResult{requestID: state.RequestID, value: value}
	d.actions.probeMu.Unlock()
	return value
}

func (d *Daemon) designSummaryReady(ctx context.Context, run model.Run, state rex.BlockState) bool {
	host, sshTarget := d.runHostTarget(run)
	if sshTarget == "" {
		info, err := os.Stat(filepath.Join(run.ArtifactDir, designSummaryFile))
		return err == nil && info.Size() > 0
	}
	return d.cachedProbe(run, "summary", state, func() (bool, error) {
		return d.worktree.RemoteFileExists(ctx, host, sshTarget, remoteRunDir(run)+"/artifacts/"+designSummaryFile)
	})
}

func (d *Daemon) designAwaitsApproval(ctx context.Context, run model.Run, state rex.BlockState) bool {
	if run.Task != model.TaskDesignImplement || !state.Reported || state.Status != model.RunIdle || run.PRNumber > 0 {
		return false
	}
	return d.cachedProbe(run, "gate", state, func() (bool, error) {
		return d.worktreeUntouched(ctx, run)
	})
}

func (d *Daemon) worktreeUntouched(ctx context.Context, run model.Run) (bool, error) {
	if strings.TrimSpace(run.WorktreePath) == "" {
		return false, errors.New("run has no worktree")
	}
	host, sshTarget := d.runHostTarget(run)
	status, err := d.worktree.Inspect(ctx, host, sshTarget, run.WorktreePath, "")
	if err != nil {
		return false, err
	}
	return status.Exists && !status.Dirty && status.Unpushed == 0, nil
}

func (d *Daemon) runHostTarget(run model.Run) (host, sshTarget string) {
	host = strings.TrimSpace(run.AssignedHost)
	if host == "" || strings.EqualFold(host, "local") {
		return "local", ""
	}
	sshTarget, _ = d.hosts.ResolveTarget(host)
	return host, sshTarget
}

func remoteRunDir(run model.Run) string {
	return "~/.dispatch/runs/" + sanitizeSlug(run.Project) + "/" + run.ID
}
