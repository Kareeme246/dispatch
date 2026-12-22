package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/prompt"
	"github.com/Kareeme246/dispatch/internal/rex"
)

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
	return &cp
}

func (d *Daemon) writeRunPrompts(run model.Run, detail *model.IssueDetail) error {
	promptCfg := d.promptConfigForRun(run)
	sysContract := prompt.RenderSystemContract(promptCfg, run)
	taskPrompt := prompt.RenderTaskPrompt(run, detail)
	promptText := prompt.Render(promptCfg, run, detail)
	if err := os.WriteFile(filepath.Join(run.RunDir, "system_prompt.md"), []byte(sysContract), 0o644); err != nil {
		return fmt.Errorf("write system prompt: %w", err)
	}
	if err := os.WriteFile(filepath.Join(run.RunDir, "task_prompt.md"), []byte(taskPrompt), 0o644); err != nil {
		return fmt.Errorf("write task prompt: %w", err)
	}
	if _, err := d.store.WritePrompt(run, promptText); err != nil {
		return fmt.Errorf("write prompt: %w", err)
	}
	return nil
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
	return okResponse(res)
}

func (d *Daemon) StartReview(ctx context.Context, params ipc.StartReviewParams) (ipc.StartReviewResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.pollMu.Lock()
	run, err := d.store.GetRun(strings.TrimSpace(params.ID))
	if err != nil {
		d.pollMu.Unlock()
		return ipc.StartReviewResult{}, err
	}
	if run.Status.IsTerminal() {
		d.pollMu.Unlock()
		return ipc.StartReviewResult{}, fmt.Errorf("cannot start review for run %s in terminal status %s", run.ID, run.Status)
	}
	anchor := strings.TrimSpace(run.RexBlockID)
	if anchor == "" {
		d.pollMu.Unlock()
		return ipc.StartReviewResult{}, fmt.Errorf("run %s has no active rex block to split", run.ID)
	}
	cwd := strings.TrimSpace(run.WorktreePath)
	if cwd == "" {
		d.pollMu.Unlock()
		return ipc.StartReviewResult{}, fmt.Errorf("run %s has no worktree path", run.ID)
	}
	rexHost := strings.TrimSpace(run.RexHost)
	if rexHost == "" && strings.TrimSpace(run.AssignedHost) != "" && !strings.EqualFold(run.AssignedHost, "local") {
		_, rexHost = d.hosts.ResolveTarget(run.AssignedHost)
	}

	cmd := BuildReviewCommand(params.Intent, params.Skip, params.Yes)
	if existing := strings.TrimSpace(run.ReviewBlockID); existing != "" {
		if exists, _, _ := d.rex.BlockExists(ctx, rexHost, existing); exists {
			d.pollMu.Unlock()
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
		Label:         "review",
		KeepOpen:      true,
		Focus:         false,
		Command:       cmd,
	})
	if err != nil {
		d.pollMu.Unlock()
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
	updated, uerr := d.store.UpdateRun(run)
	d.pollMu.Unlock()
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

func (d *Daemon) closeReviewBlock(ctx context.Context, run *model.Run) {
	if run == nil {
		return
	}
	reviewBlockID := strings.TrimSpace(run.ReviewBlockID)
	if reviewBlockID == "" {
		return
	}
	closeStart := time.Now()
	if err := d.rex.CloseBlock(ctx, run.RexHost, reviewBlockID); err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "warn",
			Component:  "rex",
			RunID:      run.ID,
			Host:       run.AssignedHost,
			Action:     "rex.close_review_block",
			DurationMS: time.Since(closeStart).Milliseconds(),
			Error:      err.Error(),
			Details:    map[string]any{"rex_host": run.RexHost, "review_block_id": reviewBlockID},
		})
	}
	run.ReviewBlockID = ""
}
