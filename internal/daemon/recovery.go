package daemon

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

const (
	offlineKeepReason      = "Rex is not answering"
	maxProvisionRetries    = 2
	sleepCheckInterval     = 5 * time.Second
	sleepJumpThreshold     = 30 * time.Second
	hostBackoffBase        = 3 * time.Second
	hostBackoffMax         = 30 * time.Second
	maxCapturedOutputLines = 30
	maxCapturedOutputBytes = 600
	lastOutputFileName     = "last_output.txt"
	resumePromptFileName   = "resume_prompt.md"
)

type hostProbeState struct {
	failures    int
	nextProbeAt time.Time
}

type runOp struct {
	name       string
	background bool
	done       chan struct{}
}

type recoveryState struct {
	mu             sync.Mutex
	hostBackoff    map[string]*hostProbeState
	sessionProbeAt map[string]time.Time
	lastSeenAt     map[string]time.Time
	inFlightOps    map[string]*runOp
	wakeGraceUntil time.Time
	nowFn          func() time.Time
	wakeMu         sync.Mutex
	wakeClock      func() (time.Time, time.Duration)
	wakeWall       time.Time
	wakeMono       time.Duration
}

func newRecoveryState() *recoveryState {
	started := time.Now()
	return &recoveryState{
		hostBackoff:    make(map[string]*hostProbeState),
		sessionProbeAt: make(map[string]time.Time),
		lastSeenAt:     make(map[string]time.Time),
		inFlightOps:    make(map[string]*runOp),
		nowFn:          time.Now,
		wakeClock: func() (time.Time, time.Duration) {
			now := time.Now()
			return now.Round(0), now.Sub(started)
		},
	}
}

func (d *Daemon) beginRunOp(ctx context.Context, runID, op string) (func(), error) {
	for {
		release, busy := d.claimRunOp(runID, &runOp{name: op, done: make(chan struct{})})
		if busy == nil {
			return release, nil
		}
		if !busy.background {
			return nil, fmt.Errorf("run %s is already %s; wait for it to finish", runID, busy.name)
		}
		select {
		case <-busy.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (d *Daemon) tryBackgroundRunOp(runID string) (func(), bool) {
	release, busy := d.claimRunOp(runID, &runOp{name: "updating", background: true, done: make(chan struct{})})
	return release, busy == nil
}

func (d *Daemon) claimRunOp(runID string, op *runOp) (func(), *runOp) {
	d.recovery.mu.Lock()
	defer d.recovery.mu.Unlock()
	if existing := d.recovery.inFlightOps[runID]; existing != nil {
		return nil, existing
	}
	d.recovery.inFlightOps[runID] = op
	return sync.OnceFunc(func() {
		d.recovery.mu.Lock()
		delete(d.recovery.inFlightOps, runID)
		d.recovery.mu.Unlock()
		close(op.done)
	}), nil
}

func (d *Daemon) noteRunSeen(runID string, now time.Time) {
	d.recovery.mu.Lock()
	defer d.recovery.mu.Unlock()
	d.recovery.lastSeenAt[runID] = now
}

func (d *Daemon) takeRunSeen(runID string) (time.Time, bool) {
	d.recovery.mu.Lock()
	defer d.recovery.mu.Unlock()
	seen, ok := d.recovery.lastSeenAt[runID]
	delete(d.recovery.lastSeenAt, runID)
	return seen, ok
}

func (d *Daemon) triggerEventPoll() {
	select {
	case d.eventCh <- struct{}{}:
	default:
	}
}

func (d *Daemon) now() time.Time {
	if d.recovery != nil && d.recovery.nowFn != nil {
		return d.recovery.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (d *Daemon) resolveRunRexHost(run model.Run) string {
	rexHost := strings.TrimSpace(run.RexHost)
	if rexHost == "" && strings.TrimSpace(run.AssignedHost) != "" && !strings.EqualFold(run.AssignedHost, "local") {
		_, rexHost = d.hosts.ResolveTarget(run.AssignedHost)
	}
	if strings.EqualFold(rexHost, "local") {
		return ""
	}
	return rexHost
}

func hostBackoffDuration(failures int) time.Duration {
	if failures <= 1 {
		return hostBackoffBase
	}
	shift := failures - 1
	if shift > 4 {
		shift = 4
	}
	dur := hostBackoffBase << shift
	if dur > hostBackoffMax {
		return hostBackoffMax
	}
	return dur
}

func provisionRetryBackoff(attempt int) time.Duration {
	if attempt <= 1 {
		return 10 * time.Second
	}
	return 30 * time.Second
}

func (d *Daemon) shouldSkipHostProbe(rexHost string, now time.Time, force bool) bool {
	if force || d.recovery == nil {
		return false
	}
	d.recovery.mu.Lock()
	defer d.recovery.mu.Unlock()
	st, ok := d.recovery.hostBackoff[rexHost]
	if !ok || st.failures == 0 {
		return false
	}
	return now.Before(st.nextProbeAt)
}

func (d *Daemon) recordHostUnreachable(rexHost string, now time.Time) int {
	if d.recovery == nil {
		return 1
	}
	d.recovery.mu.Lock()
	defer d.recovery.mu.Unlock()
	st, ok := d.recovery.hostBackoff[rexHost]
	if !ok {
		st = &hostProbeState{}
		d.recovery.hostBackoff[rexHost] = st
	}
	st.failures++
	st.nextProbeAt = now.Add(hostBackoffDuration(st.failures))
	return st.failures
}

func (d *Daemon) recordHostReachable(rexHost string) {
	if d.recovery == nil {
		return
	}
	d.recovery.mu.Lock()
	defer d.recovery.mu.Unlock()
	delete(d.recovery.hostBackoff, rexHost)
}

func (d *Daemon) inWakeGrace(now time.Time) bool {
	if d.recovery == nil {
		return false
	}
	d.recovery.mu.Lock()
	until := d.recovery.wakeGraceUntil
	d.recovery.mu.Unlock()
	return !until.IsZero() && now.Before(until)
}

func (d *Daemon) handleWakeJump(slept time.Duration) {
	now := d.now()
	grace := d.cfg.Recovery.WakeGraceDuration()
	if d.recovery != nil {
		d.recovery.mu.Lock()
		d.recovery.wakeGraceUntil = now.Add(grace)
		d.recovery.hostBackoff = make(map[string]*hostProbeState)
		d.recovery.mu.Unlock()
	}
	d.logger.Log(debuglog.Entry{
		Level:     "info",
		Component: "recovery",
		Action:    "daemon.wake_detected",
		Details: map[string]any{
			"slept_seconds":    int(slept.Seconds()),
			"wake_grace_sec":   int(grace.Seconds()),
			"detected_at_unix": now.Unix(),
		},
	})
	d.reconnectLinks()
	d.TriggerPoll()
	go func() {
		timer := time.NewTimer(grace + time.Second)
		defer timer.Stop()
		select {
		case <-d.stopCh:
			return
		case <-timer.C:
			d.TriggerPoll()
			d.TriggerTick()
		}
	}()
}

func (d *Daemon) checkWakeJump() {
	d.recovery.wakeMu.Lock()
	defer d.recovery.wakeMu.Unlock()
	wall, mono := d.recovery.wakeClock()
	lastWall, lastMono := d.recovery.wakeWall, d.recovery.wakeMono
	d.recovery.wakeWall, d.recovery.wakeMono = wall, mono
	if lastWall.IsZero() {
		return
	}
	slept := wall.Sub(lastWall)
	if slept >= sleepJumpThreshold && slept-(mono-lastMono) >= sleepJumpThreshold/2 {
		d.handleWakeJump(slept)
	}
}

func (d *Daemon) sleepWatchLoop(ctx context.Context) {
	ticker := time.NewTicker(sleepCheckInterval)
	defer ticker.Stop()
	d.checkWakeJump()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.checkWakeJump()
		}
	}
}

func (d *Daemon) initWatchers(ctx context.Context, wg *sync.WaitGroup) {
	if _, isOS := d.runner.(*execx.OSRunner); !isOS {
		return
	}
	d.startUpdateCheckLoop(ctx, wg)
	wg.Go(func() { d.watchRexEvents(ctx) })
}

func (d *Daemon) watchRexEvents(ctx context.Context) {
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		args := []string{"events", "--all", "--json"}
		sawEvent := false
		streamCommandLines(ctx, "rex", args, func(line string) {
			if strings.TrimSpace(line) != "" {
				if !sawEvent {
					sawEvent = true
					backoff = 2 * time.Second
				}
				if changesRunState(line) {
					d.triggerEventPoll()
				}
			}
		})
		if ctx.Err() != nil {
			return
		}
		if !sawEvent && backoff < 20*time.Second {
			backoff *= 2
			if backoff > 20*time.Second {
				backoff = 20 * time.Second
			}
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func clearDisconnectFields(run *model.Run) {
	run.DisconnectedAt = nil
	run.PreDisconnectStatus = ""
	run.DisconnectEscalated = false
}

func clearRecoveryFields(run *model.Run) {
	clearDisconnectFields(run)
	run.StopReason = ""
	run.ExitCode = nil
	run.LastOutputTail = ""
	run.NextRetryAt = nil
	run.PRProblem = ""
}

func formatDisconnectStatusMsg(host string, elapsed time.Duration, escalated bool) string {
	dur := formatCompactDuration(elapsed)
	if escalated {
		return fmt.Sprintf("%s unreachable (%s)", host, dur)
	}
	if elapsed < time.Second {
		return fmt.Sprintf("reconnecting to %s...", host)
	}
	return fmt.Sprintf("reconnecting to %s (%s)", host, dur)
}

func formatCompactDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	if sec < 3600 {
		m := sec / 60
		s := sec % 60
		if s == 0 {
			return fmt.Sprintf("%dm", m)
		}
		return fmt.Sprintf("%dm %ds", m, s)
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	if m == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh %dm", h, m)
}

func (d *Daemon) commitRun(run model.Run) (model.Run, error) {
	d.pollMu.Lock()
	defer d.pollMu.Unlock()
	return d.store.UpdateRun(run)
}

func recordAgentBlock(run *model.Run, windowID, blockID string) {
	run.RexWindowID = windowID
	run.RexBlockID = blockID
	run.Launches++
}

func (d *Daemon) closeRunTerminal(ctx context.Context, run model.Run) error {
	rexHost := d.resolveRunRexHost(run)
	blockID := strings.TrimSpace(run.RexBlockID)
	if blockID == "" {
		_, liveID, err := d.findLiveRunWindow(ctx, run, rexHost, run.RexSessionID)
		if err != nil {
			interrupted := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
			if !interrupted && rex.IsServerDown(err) {
				return nil
			}
			return fmt.Errorf("host %s is unreachable while looking for the agent terminal: %w", d.runHost(run), err)
		}
		blockID = liveID
	}
	return d.rex.CloseBlock(ctx, rexHost, blockID)
}

func (d *Daemon) collectOwnedBlockIDs(excludeRunID string) map[string]bool {
	out := make(map[string]bool)
	if d.store == nil {
		return out
	}
	runs, err := d.store.ListRuns(store.RunFilter{Owned: true})
	if err != nil {
		return out
	}
	for _, r := range runs {
		if r.ID == excludeRunID {
			continue
		}
		if bid := strings.TrimSpace(r.RexBlockID); bid != "" {
			out[bid] = true
		}
	}
	return out
}

func (d *Daemon) findLiveRunWindow(ctx context.Context, run model.Run, rexHost, sessionID string) (windowID, blockID string, unreachable error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", "", nil
	}
	matches, err := d.rex.FindWindowsByName(ctx, rexHost, sessionID, buildWindowName(run))
	if err != nil {
		return "", "", err
	}
	owned := d.collectOwnedBlockIDs(run.ID)
	for _, m := range matches {
		for _, pane := range m.Blocks {
			if owned[pane.ID] || pane.ID == run.ReviewBlockID || pane.Label == reviewBlockLabel {
				continue
			}
			alive, exists, blockUnreach, berr := d.rex.BlockProcessAlive(ctx, rexHost, pane.ID)
			switch {
			case blockUnreach:
				return "", "", rex.Uncertain(berr)
			case !exists:
			case !alive:
				_ = d.rex.CloseBlock(ctx, rexHost, pane.ID)
			case len(m.Blocks) == 1:
				return m.WindowID, pane.ID, nil
			default:
				isAgent, perr := d.isAgentPane(ctx, run, rexHost, pane.ID)
				if perr != nil {
					return "", "", perr
				}
				if isAgent {
					return m.WindowID, pane.ID, nil
				}
			}
		}
	}
	return "", "", nil
}

func (d *Daemon) isAgentPane(ctx context.Context, run model.Run, rexHost, blockID string) (bool, error) {
	state, err := d.rex.InspectBlockState(ctx, rexHost, blockID)
	if err != nil {
		if exists, _, existsErr := d.rex.BlockExists(ctx, rexHost, blockID); existsErr == nil && !exists {
			return false, nil
		}
		return false, rex.Uncertain(err)
	}
	return state.Reported || strings.EqualFold(state.App, run.Harness), nil
}

func recordWorktreeLease(run *model.Run, lease worktree.LeaseResult, now time.Time) (string, string) {
	run.WorktreePath = lease.Path
	run.Branch = lease.Branch
	t := now.UTC()
	run.WorktreeAcquiredAt = &t
	return lease.Path, lease.Branch
}

func isNewerWorktreeOwner(run, other model.Run) bool {
	hasRunAcq := run.WorktreeAcquiredAt != nil && !run.WorktreeAcquiredAt.IsZero()
	hasOtherAcq := other.WorktreeAcquiredAt != nil && !other.WorktreeAcquiredAt.IsZero()
	if hasRunAcq && hasOtherAcq {
		if other.WorktreeAcquiredAt.After(*run.WorktreeAcquiredAt) {
			return true
		}
		if run.WorktreeAcquiredAt.After(*other.WorktreeAcquiredAt) {
			return false
		}
	} else if hasOtherAcq != hasRunAcq {
		return hasOtherAcq
	}
	hasRunStart := run.StartedAt != nil && !run.StartedAt.IsZero()
	hasOtherStart := other.StartedAt != nil && !other.StartedAt.IsZero()
	if hasRunStart && hasOtherStart {
		if other.StartedAt.After(*run.StartedAt) {
			return true
		}
		if run.StartedAt.After(*other.StartedAt) {
			return false
		}
	}
	if other.CreatedAt.After(run.CreatedAt) {
		return true
	}
	if run.CreatedAt.After(other.CreatedAt) {
		return false
	}
	return !other.Status.IsTerminal() && run.Status.IsTerminal()
}

func (d *Daemon) newerWorktreeOwner(run model.Run, host, wtPath string) (string, error) {
	runs, err := d.store.ListRuns(store.RunFilter{Owned: true})
	if err != nil {
		return "", fmt.Errorf("check worktree owner: %w", err)
	}
	cleanTarget := filepath.Clean(strings.TrimSpace(wtPath))
	for _, other := range runs {
		if other.ID == run.ID || strings.TrimSpace(other.WorktreePath) == "" {
			continue
		}
		if !strings.EqualFold(d.runHost(other), host) || filepath.Clean(strings.TrimSpace(other.WorktreePath)) != cleanTarget {
			continue
		}
		if isNewerWorktreeOwner(run, other) {
			return other.ID, nil
		}
	}
	return "", nil
}

func (d *Daemon) rollbackClaimedRun(preClaim model.Run, claimedAt time.Time, clearedBlock bool) model.Run {
	d.pollMu.Lock()
	defer d.pollMu.Unlock()
	fresh, err := d.store.GetRun(preClaim.ID)
	if err != nil {
		return preClaim
	}
	if fresh.Status != model.RunCancelled || !fresh.UpdatedAt.Equal(claimedAt) {
		return fresh
	}
	if clearedBlock {
		preClaim.RexBlockID = ""
		preClaim.RexWindowID = ""
		preClaim.ReviewBlockID = ""
	}
	if restored, uerr := d.store.UpdateRun(preClaim); uerr == nil {
		d.broadcastEvent("run.updated", &restored)
		return restored
	}
	return fresh
}
