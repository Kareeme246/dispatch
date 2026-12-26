package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/store"
)

func (d *Daemon) maybeRetryProvisionError(ctx context.Context, run *model.Run, err error) bool {
	if run == nil || !rex.IsConnectivityError(err) || run.ProvisionAttempts >= maxProvisionRetries {
		return false
	}
	now := d.now()
	run.ProvisionAttempts++
	avoidFailedHost(run)
	backoff := provisionRetryBackoff(run.ProvisionAttempts)
	retryAt := now.Add(backoff)
	run.NextRetryAt = &retryAt
	run.Status = model.RunQueued
	run.ErrorMsg = ""
	run.FinishedAt = nil
	run.StatusMsg = fmt.Sprintf("retrying provision (%d/%d) after connection error", run.ProvisionAttempts, maxProvisionRetries)
	if !d.saveProvisioning(run) {
		return false
	}
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "retry_queued",
		Status:    model.RunQueued,
		Message:   fmt.Sprintf("%s: %v", run.StatusMsg, err),
		Source:    "daemon",
	})
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "warn",
		Component: "provision",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "provision.retry_queued",
		Error:     err.Error(),
		Details: map[string]any{
			"attempt":       run.ProvisionAttempts,
			"max_attempts":  maxProvisionRetries,
			"backoff_sec":   int(backoff.Seconds()),
			"worktree_path": run.WorktreePath,
		},
	})
	d.broadcastEvent("run.updated", run)
	go func() {
		timer := time.NewTimer(backoff)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-d.stopCh:
			return
		case <-timer.C:
			d.TriggerTick()
		}
	}()
	return true
}

func (d *Daemon) reconcileInterruptedRuns(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if d.store == nil {
		return nil
	}
	runs, err := d.store.ListRuns(store.RunFilter{Status: model.RunProvisioning})
	if err != nil {
		return err
	}
	for _, run := range runs {
		rexHost := d.resolveRunRexHost(run)

		alive := false
		blockExists := false
		blockUnreachable := false
		if strings.TrimSpace(run.RexBlockID) != "" {
			alive, blockExists, blockUnreachable, _ = d.rex.BlockProcessAlive(ctx, rexHost, run.RexBlockID)
		} else if strings.TrimSpace(run.RexSessionID) != "" {
			winID, blkID, unreachErr := d.findLiveRunWindow(ctx, run, rexHost, run.RexSessionID)
			if unreachErr != nil {
				blockUnreachable = true
			} else if blkID != "" {
				recordAgentBlock(&run, winID, blkID)
				alive = true
				blockExists = true
			}
		}

		now := d.now()
		if blockExists && alive {
			host := d.runHost(run)
			run.Status = model.RunWorking
			if run.StartedAt == nil {
				run.StartedAt = &now
			}
			run.LastSeenAt = &now
			run.StatusMsg = "running on " + host
			if updated, uerr := d.store.UpdateRun(run); uerr == nil {
				run = updated
			}
			_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
				Timestamp: now,
				RunID:     run.ID,
				Type:      "reconciled",
				Status:    model.RunWorking,
				Message:   "attached to live rex block after daemon restart",
				Source:    "daemon",
			})
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:     "info",
				Component: "reconcile",
				RunID:     run.ID,
				Host:      run.AssignedHost,
				Action:    "reconcile.attached",
				Details: map[string]any{
					"rex_host":      rexHost,
					"session_id":    run.RexSessionID,
					"window_id":     run.RexWindowID,
					"block_id":      run.RexBlockID,
					"worktree_path": run.WorktreePath,
				},
			})
			d.broadcastEvent("run.updated", &run)
			continue
		}

		if (strings.TrimSpace(run.RexBlockID) != "" || strings.TrimSpace(run.RexSessionID) != "") && blockUnreachable {
			run.PreDisconnectStatus = model.RunWorking
			run.Status = model.RunDisconnected
			run.DisconnectedAt = &now
			run.StatusMsg = "reconnecting to " + d.runHost(run) + "..."
			if updated, uerr := d.store.UpdateRun(run); uerr == nil {
				run = updated
			}
			_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
				Timestamp: now,
				RunID:     run.ID,
				Type:      "disconnected",
				Status:    model.RunDisconnected,
				Message:   "host unreachable after daemon restart; awaiting reconnect",
				Source:    "daemon",
			})
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:     "warn",
				Component: "reconcile",
				RunID:     run.ID,
				Host:      run.AssignedHost,
				Action:    "reconcile.disconnected",
				Details: map[string]any{
					"rex_host": rexHost,
					"block_id": run.RexBlockID,
				},
			})
			d.broadcastEvent("run.updated", &run)
			continue
		}

		if blockExists && !alive {
			_ = d.rex.CloseBlock(ctx, rexHost, run.RexBlockID)
		}
		if strings.TrimSpace(run.RexBlockID) != "" {
			run.RexBlockID = ""
			run.RexWindowID = ""
		}
		d.requeueInterruptedRun(run, rexHost, "re-queued after daemon restart", now)
	}

	discRuns, derr := d.store.ListRuns(store.RunFilter{Status: model.RunDisconnected})
	if derr == nil {
		now := d.now()
		grace := d.cfg.Recovery.DisconnectTimeoutDuration()
		for _, run := range discRuns {
			if run.DisconnectedAt == nil || run.DisconnectEscalated {
				continue
			}
			elapsed := now.Sub(*run.DisconnectedAt)
			if elapsed >= grace {
				run.DisconnectEscalated = true
				run.StatusMsg = formatDisconnectStatusMsg(d.runHost(run), elapsed, true)
				if updated, uerr := d.store.UpdateRun(run); uerr == nil {
					run = updated
				}
				_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
					Timestamp: now,
					RunID:     run.ID,
					Type:      "disconnected_timeout",
					Status:    model.RunDisconnected,
					Message:   run.StatusMsg,
					Source:    "daemon",
				})
				d.broadcastEvent("run.updated", &run)
			}
		}
	}
	return nil
}

func (d *Daemon) requeueInterruptedRun(run model.Run, rexHost, msg string, now time.Time) {
	run.Status = model.RunQueued
	run.StatusMsg = msg
	if updated, uerr := d.store.UpdateRun(run); uerr == nil {
		run = updated
	}
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "requeued",
		Status:    model.RunQueued,
		Message:   run.StatusMsg,
		Source:    "daemon",
	})
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "reconcile",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "reconcile.requeued",
		Details: map[string]any{
			"worktree_path": run.WorktreePath,
			"branch":        run.Branch,
			"rex_host":      rexHost,
			"session_id":    run.RexSessionID,
		},
	})
	d.broadcastEvent("run.updated", &run)
}

func (d *Daemon) openOrAttachAgentWindow(ctx context.Context, run model.Run, rexHost, sessionID, wtPath string, cmd []string, cmdStr string, checkExisting bool) (string, string, bool, error) {
	windowName := buildWindowName(run)
	if checkExisting && strings.TrimSpace(sessionID) != "" {
		winID, blkID, unreachErr := d.findLiveRunWindow(ctx, run, rexHost, sessionID)
		if unreachErr != nil {
			return "", "", false, fmt.Errorf("host %s is unreachable while checking existing window %s: %w", d.runHost(run), windowName, unreachErr)
		}
		if blkID != "" {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:     "info",
				Component: "rex",
				RunID:     run.ID,
				Host:      run.AssignedHost,
				Action:    "rex.reattached_window",
				Details: map[string]any{
					"rex_host":    rexHost,
					"session_id":  sessionID,
					"window_name": windowName,
					"window_id":   winID,
					"block_id":    blkID,
				},
			})
			return winID, blkID, true, nil
		}
	}

	winStart := time.Now()
	windowID, blockID, err := d.rex.OpenAgentWindow(ctx, rexHost, sessionID, windowName, wtPath, cmd)
	if err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "error",
			Component:  "rex",
			RunID:      run.ID,
			Host:       run.AssignedHost,
			Action:     "rex.open_window",
			Command:    cmdStr,
			DurationMS: time.Since(winStart).Milliseconds(),
			Error:      err.Error(),
			Details: map[string]any{
				"rex_host":      rexHost,
				"session_id":    sessionID,
				"window_name":   windowName,
				"worktree_path": wtPath,
			},
		})
		return "", "", false, err
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "info",
		Component:  "rex",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "rex.open_window",
		Command:    cmdStr,
		DurationMS: time.Since(winStart).Milliseconds(),
		Details: map[string]any{
			"rex_host":    rexHost,
			"session_id":  sessionID,
			"window_name": windowName,
			"window_id":   windowID,
			"block_id":    blockID,
		},
	})
	return windowID, blockID, false, nil
}

func (d *Daemon) ResumeRun(ctx context.Context, id string) (model.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runID := strings.TrimSpace(id)
	releaseOp, opErr := d.beginRunOp(ctx, runID, "resuming")
	if opErr != nil {
		return model.Run{}, opErr
	}
	defer releaseOp()

	resumeStart := time.Now()
	run, err := d.store.GetRun(runID)
	if err != nil {
		return model.Run{}, err
	}
	if run.Status == model.RunProvisioning {
		return run, errStillProvisioning(run)
	}
	if run.Status == model.RunQueued {
		return run, fmt.Errorf("cannot resume queued run %s (not started yet)", run.ID)
	}
	rexHost := d.resolveRunRexHost(run)

	if strings.TrimSpace(run.RexBlockID) != "" {
		alive, exists, unreachable, berr := d.rex.BlockProcessAlive(ctx, rexHost, run.RexBlockID)
		if unreachable {
			return run, fmt.Errorf("cannot resume run %s: host %s is unreachable (%w)", run.ID, d.runHost(run), berr)
		}
		if exists && alive {
			now := d.now()
			clearRecoveryFields(&run)
			run.Status = model.RunWorking
			run.StatusMsg = "already running in rex"
			run.ErrorMsg = ""
			run.FinishedAt = nil
			run.LastSeenAt = &now
			if run.StartedAt == nil {
				run.StartedAt = &now
			}

			d.pollMu.Lock()
			delete(d.unreachableCount, run.ID)
			d.pollMu.Unlock()

			updated, uerr := d.store.UpdateRun(run)
			if uerr != nil {
				return run, uerr
			}
			run = updated

			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "info",
				Component:  "daemon",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "resume.already_running",
				DurationMS: time.Since(resumeStart).Milliseconds(),
				Details: map[string]any{
					"worktree_path": run.WorktreePath,
					"rex_host":      rexHost,
					"session_id":    run.RexSessionID,
					"window_id":     run.RexWindowID,
					"block_id":      run.RexBlockID,
				},
			})

			d.broadcastEvent("run.updated", &run)
			return run, nil
		}
		if exists && !alive {
			_ = d.rex.CloseBlock(ctx, rexHost, run.RexBlockID)
		}
		run.RexBlockID = ""
		run.RexWindowID = ""
	}

	if strings.TrimSpace(run.WorktreePath) == "" {
		err := fmt.Errorf("run %s has no preserved worktree to resume", run.ID)
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:     "warn",
			Component: "daemon",
			RunID:     run.ID,
			Host:      run.AssignedHost,
			Action:    "run.resume",
			Error:     err.Error(),
		})
		return run, err
	}
	if ownerID, oerr := d.newerWorktreeOwner(run, d.runHost(run), run.WorktreePath); oerr != nil {
		return run, oerr
	} else if ownerID != "" {
		return run, fmt.Errorf("cannot resume run %s: worktree %s now belongs to newer run %s", run.ID, run.WorktreePath, ownerID)
	}

	if _, isOS := d.runner.(*execx.OSRunner); isOS && !isRemoteRexHost(rexHost) {
		if _, statErr := os.Stat(run.WorktreePath); statErr != nil {
			return run, fmt.Errorf("preserved worktree %s is missing: %w", run.WorktreePath, statErr)
		}
	}

	d.bindSessionProbe(&run, d.probeSessionID(ctx, run, rexHost, d.now(), true), d.now())

	envArtifactDir := run.ArtifactDir
	if isRemoteRexHost(rexHost) {
		envArtifactDir = "~/.dispatch/runs/" + sanitizeSlug(run.Project) + "/" + run.ID + "/artifacts"
	}
	dispatchEnv := d.buildResumeDispatchEnv(ctx, run, envArtifactDir)
	resumeOpts := d.prepareResumePromptFiles(ctx, run, rexHost)
	resumeOpts.SessionID = strings.TrimSpace(run.HarnessSessionID)
	resumeOpts.LogFile = d.agyLogPathForRun(run, rexHost)

	cmdStart := time.Now()
	cmd, err := d.trustedHarnesses(ctx, run, run.WorktreePath).BuildResumeCommandWithRecovery(run.Harness, run.Model, run.Effort, dispatchEnv, resumeOpts)
	if err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "error",
			Component:  "provision",
			RunID:      run.ID,
			Host:       run.AssignedHost,
			Action:     "harness.build_resume_cmd",
			DurationMS: time.Since(cmdStart).Milliseconds(),
			Error:      err.Error(),
			Details: map[string]any{
				"harness": run.Harness,
				"model":   run.Model,
				"effort":  run.Effort,
			},
		})
		return run, fmt.Errorf("build resume command: %w", err)
	}
	cmdStr := strings.Join(cmd, " ")
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "info",
		Component:  "provision",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "harness.build_resume_cmd",
		Command:    cmdStr,
		DurationMS: time.Since(cmdStart).Milliseconds(),
		Details: map[string]any{
			"harness":            run.Harness,
			"harness_session_id": run.HarnessSessionID,
			"model":              run.Model,
			"effort":             run.Effort,
		},
	})

	sessStart := time.Now()
	sessionID, err := d.rex.EnsureProjectSession(ctx, rexHost, run.Project, run.WorktreePath)
	if err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "error",
			Component:  "rex",
			RunID:      run.ID,
			Host:       run.AssignedHost,
			Action:     "rex.ensure_session",
			DurationMS: time.Since(sessStart).Milliseconds(),
			Error:      err.Error(),
			Details: map[string]any{
				"rex_host":      rexHost,
				"project":       run.Project,
				"worktree_path": run.WorktreePath,
			},
		})
		return run, fmt.Errorf("ensure rex session: %w", err)
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "info",
		Component:  "rex",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "rex.ensure_session",
		DurationMS: time.Since(sessStart).Milliseconds(),
		Details: map[string]any{
			"rex_host":   rexHost,
			"project":    run.Project,
			"session_id": sessionID,
		},
	})

	run.RexHost = rexHost
	run.RexSessionID = sessionID
	if run.Status.IsActive() {
		clearDisconnectFields(&run)
		run.Status = model.RunParked
		run.StopReason = model.StopReasonBlockVanished
		run.StatusMsg = "Rex terminal closed · worktree kept"
	}
	run, err = d.commitRun(run)
	if err != nil {
		return run, err
	}
	loadedAt := run.UpdatedAt
	launchedAt := d.now()
	windowID, blockID, reattached, err := d.openOrAttachAgentWindow(ctx, run, rexHost, sessionID, run.WorktreePath, cmd, cmdStr, true)
	if err != nil {
		return run, fmt.Errorf("open rex resume window: %w", err)
	}

	now := d.now()
	clearRecoveryFields(&run)
	recordAgentBlock(&run, windowID, blockID)
	run.Status = model.RunWorking
	if reattached {
		run.StatusMsg = "already running in rex"
	} else {
		run.StatusMsg = "resumed in preserved worktree"
		run.SessionRecheckFrom = nil
		if run.HarnessSessionID != "" && d.harnesses.NeedsSessionDiscovery(run.Harness) {
			run.SessionRecheckFrom = &launchedAt
		}
	}
	run.ErrorMsg = ""
	run.FinishedAt = nil
	run.LastSeenAt = &now
	if run.StartedAt == nil {
		run.StartedAt = &now
	}

	updated, err := d.saveResumed(ctx, run, loadedAt)
	if err != nil {
		return updated, err
	}
	run = updated

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "resumed",
		Status:    model.RunWorking,
		Message:   "resumed in preserved worktree",
		Source:    "daemon",
	})

	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "info",
		Component:  "daemon",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "run.resumed",
		DurationMS: time.Since(resumeStart).Milliseconds(),
		Details: map[string]any{
			"worktree_path": run.WorktreePath,
			"rex_host":      run.RexHost,
			"session_id":    run.RexSessionID,
			"window_id":     run.RexWindowID,
			"block_id":      run.RexBlockID,
		},
	})

	d.broadcastEvent("run.updated", &run)
	return run, nil
}

func (d *Daemon) ResumeAllRuns(ctx context.Context, interruptedOnly bool) (ipc.ResumeAllResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runs, err := d.store.ListRuns(store.RunFilter{Status: model.RunParked})
	if err != nil {
		return ipc.ResumeAllResult{}, err
	}
	res := ipc.ResumeAllResult{
		Resumed: make([]model.Run, 0),
	}
	for _, r := range runs {
		if strings.TrimSpace(r.WorktreePath) == "" {
			continue
		}
		if interruptedOnly && !r.WasInterrupted() {
			continue
		}
		resumed, rerr := d.ResumeRun(ctx, r.ID)
		if rerr != nil {
			res.Failed = append(res.Failed, ipc.ResumeFailure{
				RunID: r.ID,
				Error: rerr.Error(),
			})
			continue
		}
		res.Resumed = append(res.Resumed, resumed)
	}
	return res, nil
}

func (d *Daemon) prepareResumePromptFiles(ctx context.Context, run model.Run, rexHost string) harness.ResumeOptions {
	if strings.TrimSpace(run.RunDir) == "" {
		return harness.ResumeOptions{}
	}
	recoveryText := buildRecoveryPrompt(run)
	localRecoveryPath := filepath.Join(run.RunDir, resumePromptFileName)
	if err := os.WriteFile(localRecoveryPath, []byte(recoveryText), 0o644); err != nil {
		return harness.ResumeOptions{}
	}

	opts := harness.ResumeOptions{
		RecoveryPromptFile: localRecoveryPath,
	}
	localSysPath := filepath.Join(run.RunDir, "system_prompt.md")
	localTaskPath := filepath.Join(run.RunDir, "task_prompt.md")
	localPromptPath := filepath.Join(run.RunDir, "prompt.md")

	if _, err := os.Stat(localSysPath); err == nil {
		opts.SystemPromptFile = localSysPath
	}
	if _, err := os.Stat(localTaskPath); err == nil {
		opts.TaskPromptFile = localTaskPath
	} else if _, err := os.Stat(localPromptPath); err == nil {
		opts.TaskPromptFile = localPromptPath
	}

	if !isRemoteRexHost(rexHost) {
		return opts
	}

	sshTarget, _ := d.hosts.ResolveTarget(d.runHost(run))
	if sshTarget == "" {
		return harness.ResumeOptions{}
	}
	remoteRunDir := "~/.dispatch/runs/" + sanitizeSlug(run.Project) + "/" + run.ID
	syncedRecovery, err := d.worktree.SyncFileToRemote(ctx, sshTarget, remoteRunDir, resumePromptFileName, []byte(recoveryText))
	if err != nil {
		return harness.ResumeOptions{}
	}
	opts.RecoveryPromptFile = syncedRecovery
	opts.SystemPromptFile = ""
	opts.TaskPromptFile = ""

	if raw, rerr := os.ReadFile(localSysPath); rerr == nil {
		if synced, serr := d.worktree.SyncFileToRemote(ctx, sshTarget, remoteRunDir, "system_prompt.md", raw); serr == nil {
			opts.SystemPromptFile = synced
		}
	}
	if raw, rerr := os.ReadFile(localTaskPath); rerr == nil {
		if synced, serr := d.worktree.SyncFileToRemote(ctx, sshTarget, remoteRunDir, "task_prompt.md", raw); serr == nil {
			opts.TaskPromptFile = synced
		}
	} else if raw, rerr := os.ReadFile(localPromptPath); rerr == nil {
		if synced, serr := d.worktree.SyncFileToRemote(ctx, sshTarget, remoteRunDir, "prompt.md", raw); serr == nil {
			opts.TaskPromptFile = synced
		}
	}
	return opts
}

func buildRecoveryPrompt(run model.Run) string {
	if run.Status == model.RunAwaitingMerge {
		return buildReviewFollowUpPrompt(run)
	}
	var b strings.Builder
	b.WriteString("Your previous dispatch session was interrupted and has been resumed in the same preserved git worktree.")
	cause := describeStopCause(run)
	if cause != "" {
		b.WriteString("\n\nInterruption cause: ")
		b.WriteString(cause)
	}
	if strings.TrimSpace(run.LastOutputTail) != "" {
		b.WriteString("\n\nLast terminal output before stopping:\n```\n")
		b.WriteString(strings.TrimSpace(run.LastOutputTail))
		b.WriteString("\n```")
	}
	b.WriteString("\n\nBefore making new edits, run `git status`, `git diff`, and `git log -n 5` to see what work is already in this worktree, verify where you left off, and continue completing the task according to the Dispatch system contract.\n")
	return b.String()
}

func describeStopCause(run model.Run) string {
	if msg := strings.TrimSpace(run.ErrorMsg); msg != "" {
		return msg
	}
	switch run.StopReason {
	case model.StopReasonProcessCrashed:
		if run.ExitCode != nil {
			return fmt.Sprintf("agent process crashed (exit code %d)", *run.ExitCode)
		}
		return "agent process crashed"
	case model.StopReasonBlockVanished:
		return "Rex terminal closed or server restarted"
	case model.StopReasonUserSuspend:
		return "run was previously suspended by the user"
	case model.StopReasonProcessExited:
		return "agent process exited before delivering"
	default:
		return strings.TrimSpace(run.StatusMsg)
	}
}
