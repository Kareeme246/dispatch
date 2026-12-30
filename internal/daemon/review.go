package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
)

const reviewBlockLabel = "review"

func BuildReviewCommand(intent, skip string, yes bool) []string {
	intent = strings.TrimSpace(intent)
	skip = strings.TrimSpace(skip)
	var cmd []string
	if intent != "" {
		cmd = []string{"no-mistakes", "axi", "run", "--intent", intent}
	} else {
		cmd = []string{"no-mistakes"}
	}
	if skip != "" {
		cmd = append(cmd, "--skip", skip)
	}
	if yes {
		cmd = append(cmd, "--yes")
	}
	return cmd
}

func (d *Daemon) resolveSplitReviewBlock(req model.DispatchRequest) bool {
	if req.SplitReviewBlock != nil {
		return *req.SplitReviewBlock
	}
	if d.cfg != nil {
		return d.cfg.Hooks.SplitReviewBlock
	}
	return false
}

func (d *Daemon) promptConfigForRun(run model.Run) *config.Config {
	if d.cfg == nil {
		cfg := config.DefaultConfig("")
		cfg.Hooks.SplitReviewBlock = run.SplitReviewBlock
		return cfg
	}
	cp := *d.cfg
	cp.Hooks.SplitReviewBlock = run.SplitReviewBlock
	cp.Hooks.Design = withHookPrompt(cp.Hooks.Design, run.HookPrompts.Design)
	cp.Hooks.Review = withHookPrompt(cp.Hooks.Review, run.HookPrompts.Review)
	return &cp
}

func (d *Daemon) handleStartReviewRPC(ctx context.Context, req ipc.Request) ipc.Response {
	var params ipc.StartReviewParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return errResponse(fmt.Errorf("invalid run.review params: %w", err))
	}
	res, err := d.StartReview(ctx, params)
	if err != nil {
		return errResponse(err)
	}
	res.Run = d.shown(res.Run)
	return okResponse(res)
}

func (d *Daemon) StartReview(ctx context.Context, params ipc.StartReviewParams) (ipc.StartReviewResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runID := strings.TrimSpace(params.ID)
	releaseOp, opErr := d.beginOwnedOp(ctx, runID, "starting a review")
	if opErr != nil {
		return ipc.StartReviewResult{}, opErr
	}
	defer releaseOp()
	run, err := d.store.GetRun(runID)
	if err != nil {
		return ipc.StartReviewResult{}, err
	}
	if err := refuseInSandbox(run, "its review runs inside it and not on this machine; ask the agent to run /no-mistakes"); err != nil {
		return ipc.StartReviewResult{}, err
	}
	if run.Status.IsTerminal() {
		return ipc.StartReviewResult{}, fmt.Errorf("cannot start review for run %s in terminal status %s", run.ID, run.Status)
	}
	anchor := strings.TrimSpace(run.RexBlockID)
	if anchor == "" {
		return ipc.StartReviewResult{}, fmt.Errorf("run %s has no active rex block to split", run.ID)
	}
	cwd := strings.TrimSpace(run.WorktreePath)
	if cwd == "" {
		return ipc.StartReviewResult{}, fmt.Errorf("run %s has no worktree path", run.ID)
	}
	rexHost := d.resolveRunRexHost(run)

	cmd := BuildReviewCommand(params.Intent, params.Skip, params.Yes)
	if existing := strings.TrimSpace(run.ReviewBlockID); existing != "" {
		if exists, _, _ := d.rex.BlockExists(ctx, rexHost, existing); exists {
			return ipc.StartReviewResult{
				Run:         run,
				BlockID:     existing,
				Command:     cmd,
				AlreadyOpen: true,
			}, nil
		}
	}

	splitStart := time.Now()
	blockID, err := d.rex.SplitBlock(ctx, rex.SplitBlockOptions{
		RexHost:       rexHost,
		AnchorBlockID: anchor,
		SessionID:     strings.TrimSpace(run.RexSessionID),
		Direction:     "right",
		Cwd:           cwd,
		Label:         reviewBlockLabel,
		KeepOpen:      true,
		Focus:         false,
		Command:       cmd,
	})
	if err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "error",
			Component:  "rex",
			RunID:      run.ID,
			Host:       run.AssignedHost,
			Action:     "rex.split_review",
			Command:    strings.Join(cmd, " "),
			DurationMS: time.Since(splitStart).Milliseconds(),
			Error:      err.Error(),
			Details: map[string]any{
				"rex_host":        rexHost,
				"anchor_block_id": anchor,
				"worktree_path":   cwd,
			},
		})
		return ipc.StartReviewResult{}, fmt.Errorf("open split review block for run %s: %w", run.ID, err)
	}

	run.ReviewBlockID = blockID
	updated, uerr := d.commitRun(run)
	if uerr != nil {
		return ipc.StartReviewResult{}, uerr
	}
	run = updated

	now := time.Now().UTC()
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "review",
		Status:    run.Status,
		Message:   "started review pipeline in split block " + blockID,
		Source:    "daemon",
	})
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "info",
		Component:  "rex",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "rex.split_review",
		Command:    strings.Join(cmd, " "),
		DurationMS: time.Since(splitStart).Milliseconds(),
		Details: map[string]any{
			"rex_host":        rexHost,
			"anchor_block_id": anchor,
			"review_block_id": blockID,
			"worktree_path":   cwd,
		},
	})
	d.broadcastEvent("run.updated", &run)
	return ipc.StartReviewResult{
		Run:         run,
		BlockID:     blockID,
		Command:     cmd,
		AlreadyOpen: false,
	}, nil
}

func (d *Daemon) closeReviewBlock(ctx context.Context, run *model.Run) error {
	reviewBlockID := strings.TrimSpace(run.ReviewBlockID)
	if reviewBlockID == "" {
		return nil
	}
	rexHost := d.resolveRunRexHost(*run)
	closeStart := time.Now()
	if err := d.rex.CloseBlock(ctx, rexHost, reviewBlockID); err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "warn",
			Component:  "rex",
			RunID:      run.ID,
			Host:       run.AssignedHost,
			Action:     "rex.close_review_block",
			DurationMS: time.Since(closeStart).Milliseconds(),
			Error:      err.Error(),
			Details:    map[string]any{"rex_host": rexHost, "review_block_id": reviewBlockID},
		})
		return fmt.Errorf("close review terminal %s for run %s: %w", reviewBlockID, run.ID, err)
	}
	run.ReviewBlockID = ""
	return nil
}

func (d *Daemon) closeRunPanes(ctx context.Context, run *model.Run) error {
	err := d.closeRunBlock(ctx, *run)
	if reviewErr := d.closeReviewBlock(ctx, run); err == nil {
		err = reviewErr
	}
	return err
}
