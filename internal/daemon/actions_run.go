package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
)

const (
	designApprovedMessage = "Design approved. Proceed with implementation."
	answerCheckAttempts   = 6
	answerCheckInterval   = 250 * time.Millisecond
)

var errPromptChanged = errors.New("the permission prompt changed since you saw it. Nothing was sent; read the new prompt first")

func (d *Daemon) RunAction(ctx context.Context, params ipc.RunActionParams) (ipc.RunActionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if params.Kind != model.ActionSend && !model.ValidRunActionKind(params.Kind) {
		return ipc.RunActionResult{}, ipc.UnknownRunAction(params.Kind)
	}
	runID := strings.TrimSpace(params.ID)
	if params.Kind == model.ActionJump {
		return d.jumpAction(ctx, runID, params.ViewerBlock)
	}

	op := "answering a request"
	if params.Kind == model.ActionSend {
		op = "sending a message"
	}
	release, err := d.beginRunOp(ctx, runID, op)
	if err != nil {
		return ipc.RunActionResult{}, err
	}
	defer release()
	run, err := d.store.GetRun(runID)
	if err != nil {
		return ipc.RunActionResult{}, err
	}
	if !screenAction(params.Kind) {
		if err := mayTouch(run); err != nil {
			return ipc.RunActionResult{}, err
		}
	}
	if !run.Status.IsActive() || run.Status == model.RunDisconnected || strings.TrimSpace(run.RexBlockID) == "" {
		return ipc.RunActionResult{}, fmt.Errorf("run %s is %s, so %s is not available", run.ID, run.Status, params.Kind)
	}

	var res ipc.RunActionResult
	switch params.Kind {
	case model.ActionApprove, model.ActionDeny:
		res, err = d.answerPermission(ctx, run, params.Kind, strings.TrimSpace(params.PromptHash))
		d.TriggerPoll()
	case model.ActionApproveDesign:
		res, err = d.approveDesign(ctx, run)
		d.TriggerPoll()
	case model.ActionSend:
		res, err = d.sendMessage(ctx, run, params.Text)
		d.TriggerPoll()
	case model.ActionOpenBoard:
		res, err = d.openBoard(ctx, run)
	case model.ActionOpenReview:
		res, err = d.openReview(ctx, run, params.ViewerBlock)
	}
	d.logRunAction(run, params, res, err)
	if err != nil {
		return ipc.RunActionResult{}, err
	}
	res.Run = d.shown(run)
	res.Kind = params.Kind
	return res, nil
}

func screenAction(kind model.RunActionKind) bool {
	return kind == model.ActionOpenBoard || kind == model.ActionOpenReview || kind == model.ActionJump
}

func (d *Daemon) jumpAction(ctx context.Context, runID, viewerBlock string) (ipc.RunActionResult, error) {
	if _, err := d.FocusRun(ctx, runID, viewerBlock); err != nil {
		return ipc.RunActionResult{}, err
	}
	run, err := d.store.GetRun(runID)
	if err != nil {
		return ipc.RunActionResult{}, err
	}
	return ipc.RunActionResult{Run: d.shown(run), Kind: model.ActionJump, Message: "Jumped to the agent's Rex block"}, nil
}

func (d *Daemon) checkAgent(ctx context.Context, rexHost, blockID string) (rex.BlockState, error) {
	state, err := d.rex.InspectBlockState(ctx, rexHost, blockID)
	if err == nil {
		err = state.ProcessErr
	}
	if err != nil {
		return rex.BlockState{}, fmt.Errorf("could not check the agent. Nothing was sent: %w", err)
	}
	return state, nil
}

func (d *Daemon) answerPermission(ctx context.Context, run model.Run, kind model.RunActionKind, wantHash string) (ipc.RunActionResult, error) {
	if wantHash == "" {
		return ipc.RunActionResult{}, fmt.Errorf("%s needs the hash of the prompt you read. Nothing was sent", kind)
	}
	rexHost := d.resolveRunRexHost(run)
	state, err := d.checkAgent(ctx, rexHost, run.RexBlockID)
	if err != nil {
		return ipc.RunActionResult{}, err
	}
	if state.ProcessExited || state.Status != model.RunBlocked || state.BlockedOn != model.BlockedOnPermission {
		return ipc.RunActionResult{}, errors.New("the agent is no longer waiting for permission. Nothing was sent")
	}
	prompt, profile, err := d.readPermissionPrompt(ctx, run, rexHost, state)
	if err != nil {
		return ipc.RunActionResult{}, fmt.Errorf("nothing was sent: %w", err)
	}
	if prompt.Hash != wantHash {
		return ipc.RunActionResult{}, errPromptChanged
	}
	keys, verb := profile.Keys.Approve, "Approved"
	if kind == model.ActionDeny {
		keys, verb = profile.Keys.Deny, "Denied"
	}
	if err := d.rex.SendKeys(ctx, rexHost, run.RexBlockID, keys); err != nil {
		return ipc.RunActionResult{}, fmt.Errorf("could not confirm that the keys reached the agent; jump to check: %w", err)
	}
	if !d.promptCleared(ctx, run, rexHost, state.RequestID) {
		return ipc.RunActionResult{}, fmt.Errorf("sent %s, but the prompt is still open; jump to check", strings.Join(keys, " "))
	}
	return ipc.RunActionResult{Message: verb + " the permission prompt"}, nil
}

func (d *Daemon) promptCleared(ctx context.Context, run model.Run, rexHost, requestID string) bool {
	return d.agentReaches(ctx, run, rexHost, func(state rex.BlockState) bool {
		return state.Status != model.RunBlocked || state.RequestID != requestID
	})
}

func (d *Daemon) agentReaches(ctx context.Context, run model.Run, rexHost string, wanted func(rex.BlockState) bool) bool {
	for range answerCheckAttempts {
		state, err := d.rex.InspectBlockState(ctx, rexHost, run.RexBlockID)
		if err == nil && wanted(state) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(answerCheckInterval):
		}
	}
	return false
}

func (d *Daemon) approveDesign(ctx context.Context, run model.Run) (ipc.RunActionResult, error) {
	rexHost := d.resolveRunRexHost(run)
	state, err := d.checkAgent(ctx, rexHost, run.RexBlockID)
	if err != nil {
		return ipc.RunActionResult{}, err
	}
	if !designSummaryReady(run) || !d.designAwaitsApproval(ctx, run, state) {
		return ipc.RunActionResult{}, errors.New("the agent is not waiting for design approval. Nothing was sent")
	}
	state, err = d.checkAgent(ctx, rexHost, run.RexBlockID)
	if err != nil {
		return ipc.RunActionResult{}, err
	}
	if state.ProcessExited || !state.Reported || state.Status != model.RunIdle {
		return ipc.RunActionResult{}, errors.New("the agent moved on before the approval was sent. Nothing was sent")
	}
	if err := d.rex.SubmitText(ctx, rexHost, run.RexBlockID, designApprovedMessage); err != nil {
		return ipc.RunActionResult{}, fmt.Errorf("could not confirm that the message reached the agent; jump to check: %w", err)
	}
	return ipc.RunActionResult{Message: "Approved the design"}, nil
}

func (d *Daemon) openBoard(ctx context.Context, run model.Run) (ipc.RunActionResult, error) {
	boardURL := d.runBoardURL(ctx, run)
	if boardURL == "" {
		return ipc.RunActionResult{}, fmt.Errorf("run %s has no Lavish board", run.ID)
	}
	url, err := d.reachableURL(ctx, run, boardURL)
	if err != nil {
		return ipc.RunActionResult{}, err
	}
	return ipc.RunActionResult{Message: "Board is ready", URL: url}, nil
}

func (d *Daemon) openReview(ctx context.Context, run model.Run, viewerBlock string) (ipc.RunActionResult, error) {
	if strings.TrimSpace(run.ReviewBlockID) == "" {
		return ipc.RunActionResult{}, fmt.Errorf("run %s has no review block", run.ID)
	}
	_, err := d.rex.FocusRun(ctx, rex.FocusTarget{
		RexHost:     d.resolveRunRexHost(run),
		SessionID:   run.RexSessionID,
		WindowID:    run.RexWindowID,
		BlockID:     run.ReviewBlockID,
		ViewerBlock: strings.TrimSpace(viewerBlock),
	})
	if err != nil {
		return ipc.RunActionResult{}, err
	}
	return ipc.RunActionResult{Message: "Jumped to the review block"}, nil
}

func (d *Daemon) logRunAction(run model.Run, params ipc.RunActionParams, res ipc.RunActionResult, err error) {
	entry := debuglog.Entry{
		Level:     "info",
		Component: "actions",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "actions." + string(params.Kind),
		Details:   map[string]any{"prompt_hash": params.PromptHash, "message": res.Message},
	}
	message := res.Message
	if err != nil {
		entry.Level, entry.Error = "warn", err.Error()
		message = fmt.Sprintf("%s not done: %v", params.Kind, err)
	}
	d.logRun(run, entry)
	d.appendEvent(run, model.RunEvent{
		Timestamp: time.Now().UTC(),
		RunID:     run.ID,
		Type:      "action." + string(params.Kind),
		Status:    run.Status,
		Message:   message,
		Source:    "daemon",
	})
}
