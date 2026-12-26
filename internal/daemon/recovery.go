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
	offlineKeepReason          = "remote host is unreachable"
	maxProvisionRetries        = 2
	sleepCheckInterval         = 5 * time.Second
	sleepJumpThreshold         = 30 * time.Second
	hostBackoffBase            = 3 * time.Second
	hostBackoffMax             = 30 * time.Second
	cleanupBackoffBase         = 5 * time.Second
	cleanupBackoffMax          = 60 * time.Second
	cleanupErrSuffix           = " · last cleanup error: "
	maxCapturedOutputLines     = 30
	maxCapturedOutputBytes     = 600
	lastOutputFileName         = "last_output.txt"
	resumePromptFileName       = "resume_prompt.md"
	offlineClosedPendingMsg    = "closed locally while host offline · remote cleanup pending"
	offlineClosedCleanedMsg    = "closed locally while host offline · remote cleanup completed"
	offlineCancelledPendingMsg = "cancelled locally · remote stop pending"
	offlineCancelledStoppedMsg = "cancelled locally · remote stop completed"
)

type hostProbeState struct {
	failures    int
	nextProbeAt time.Time
}

type cleanupRetryState struct {
	rexHost     string
	attempts    int
	nextRetryAt time.Time
}

type runOp struct {
	name       string
	background bool
	done       chan struct{}
}

type recoveryState struct {
	mu             sync.Mutex
	hostBackoff    map[string]*hostProbeState
	cleanupBackoff map[string]*cleanupRetryState
	sessionProbeAt map[string]time.Time
	lastSeenAt     map[string]time.Time
	inFlightOps    map[string]*runOp
	wakeGraceUntil time.Time
	watchers       map[string]context.CancelFunc
	watcherCtx     context.Context
	watcherWG      *sync.WaitGroup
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
		cleanupBackoff: make(map[string]*cleanupRetryState),
		sessionProbeAt: make(map[string]time.Time),
		lastSeenAt:     make(map[string]time.Time),
		inFlightOps:    make(map[string]*runOp),
		watchers:       make(map[string]context.CancelFunc),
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

func cleanupBackoffDuration(attempts int) time.Duration {
	if attempts <= 1 {
		return cleanupBackoffBase
	}
	shift := attempts - 1
	if shift > 4 {
		shift = 4
	}
	dur := cleanupBackoffBase << shift
	if dur > cleanupBackoffMax {
		return cleanupBackoffMax
	}
	return dur
}

func (d *Daemon) shouldSkipCleanupRetry(runID string, now time.Time) bool {
	if d.recovery == nil {
		return false
	}
	d.recovery.mu.Lock()
	defer d.recovery.mu.Unlock()
	st, ok := d.recovery.cleanupBackoff[runID]
	if !ok || st.attempts == 0 {
		return false
	}
	return now.Before(st.nextRetryAt)
}

func (d *Daemon) recordCleanupRetry(runID, rexHost string, now time.Time) {
	if d.recovery == nil {
		return
	}
	d.recovery.mu.Lock()
	defer d.recovery.mu.Unlock()
	st, ok := d.recovery.cleanupBackoff[runID]
	if !ok {
		st = &cleanupRetryState{}
		d.recovery.cleanupBackoff[runID] = st
	}
	st.rexHost = rexHost
	st.attempts++
	st.nextRetryAt = now.Add(cleanupBackoffDuration(st.attempts))
}

func (d *Daemon) clearCleanupRetry(runID string) {
	if d.recovery == nil {
		return
	}
	d.recovery.mu.Lock()
	delete(d.recovery.cleanupBackoff, runID)
	d.recovery.mu.Unlock()
}

func stripCleanupErrorSuffix(msg string) string {
	if idx := strings.Index(msg, cleanupErrSuffix); idx >= 0 {
		return strings.TrimSpace(msg[:idx])
	}
	return strings.TrimSpace(msg)
}

func appendCleanupErrorSuffix(msg string, err error) string {
	base := stripCleanupErrorSuffix(msg)
	detail := strings.Join(strings.Fields(err.Error()), " ")
	if len(detail) > 160 {
		detail = detail[:157] + "..."
	}
	if base == "" {
		return "remote cleanup retry pending" + cleanupErrSuffix + detail
	}
	return base + cleanupErrSuffix + detail
}

func (d *Daemon) recordHostReachable(rexHost string) {
	if d.recovery == nil {
		return
	}
	d.recovery.mu.Lock()
	prev, had := d.recovery.hostBackoff[rexHost]
	wasDown := had && prev != nil && prev.failures > 0
	delete(d.recovery.hostBackoff, rexHost)
	if wasDown {
		for id, st := range d.recovery.cleanupBackoff {
			if st != nil && st.rexHost == rexHost {
				delete(d.recovery.cleanupBackoff, id)
			}
		}
	}
	d.recovery.mu.Unlock()
	if wasDown && isRemoteRexHost(rexHost) {
		d.recycleHostWatcher(rexHost)
	}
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
		d.recovery.cleanupBackoff = make(map[string]*cleanupRetryState)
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
	d.recycleRemoteWatchers()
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
	d.recovery.mu.Lock()
	d.recovery.watcherCtx = ctx
	d.recovery.watcherWG = wg
	d.recovery.mu.Unlock()

	d.ensureHostWatcher("")
	for _, hc := range d.cfg.Hosts {
		rh := strings.TrimSpace(hc.RexHost)
		if isRemoteRexHost(rh) {
			d.ensureHostWatcher(rh)
		}
	}
}

func (d *Daemon) syncHostWatchers(hostList []model.HostMetrics) {
	if _, isOS := d.runner.(*execx.OSRunner); !isOS || d.recovery == nil {
		return
	}
	for _, hm := range hostList {
		rh := strings.TrimSpace(hm.RexHost)
		if isRemoteRexHost(rh) {
			d.ensureHostWatcher(rh)
		}
	}
}

func (d *Daemon) ensureHostWatcher(rexHost string) {
	if d.recovery == nil {
		return
	}
	key := strings.TrimSpace(rexHost)
	if strings.EqualFold(key, "local") {
		key = ""
	}
	d.recovery.mu.Lock()
	if d.recovery.watcherCtx == nil || d.recovery.watcherWG == nil {
		d.recovery.mu.Unlock()
		return
	}
	if _, exists := d.recovery.watchers[key]; exists {
		d.recovery.mu.Unlock()
		return
	}
	wCtx, cancel := context.WithCancel(d.recovery.watcherCtx)
	d.recovery.watchers[key] = cancel
	wg := d.recovery.watcherWG
	wg.Add(1)
	d.recovery.mu.Unlock()

	go func() {
		defer wg.Done()
		d.watchRexEventsCtx(wCtx, key)
	}()
}

func (d *Daemon) recycleRemoteWatchers() {
	if d.recovery == nil {
		return
	}
	d.recovery.mu.Lock()
	if d.recovery.watcherCtx == nil || d.recovery.watcherWG == nil {
		d.recovery.mu.Unlock()
		return
	}
	remotes := make([]string, 0, len(d.recovery.watchers))
	for key, cancel := range d.recovery.watchers {
		if key == "" {
			continue
		}
		cancel()
		delete(d.recovery.watchers, key)
		remotes = append(remotes, key)
	}
	d.recovery.mu.Unlock()

	for _, rh := range remotes {
		d.ensureHostWatcher(rh)
	}
}

func (d *Daemon) recycleHostWatcher(rexHost string) {
	if d.recovery == nil {
		return
	}
	key := strings.TrimSpace(rexHost)
	if !isRemoteRexHost(key) {
		return
	}
	d.recovery.mu.Lock()
	if d.recovery.watcherCtx == nil || d.recovery.watcherWG == nil {
		d.recovery.mu.Unlock()
		return
	}
	if cancel, ok := d.recovery.watchers[key]; ok {
		cancel()
		delete(d.recovery.watchers, key)
	}
	d.recovery.mu.Unlock()
	d.ensureHostWatcher(key)
}

func (d *Daemon) watchRexEventsCtx(ctx context.Context, rexHost string) {
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		args := []string{"events", "--all", "--json"}
		if isRemoteRexHost(rexHost) {
			args = append([]string{"-S", strings.TrimSpace(rexHost)}, args...)
		}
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
	run.PendingCleanup = false
	run.PendingWorktreeCleanup = false
	run.PendingCleanupHead = ""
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

func (d *Daemon) drainPendingCleanups(ctx context.Context, reachableHosts map[string]bool, forceAll bool) {
	runs, err := d.store.ListRuns(store.RunFilter{})
	if err != nil {
		return
	}
	now := d.now()
	byHost := make(map[string][]model.Run)
	hostOrder := make([]string, 0)
	for _, run := range runs {
		if !run.PendingCleanup {
			continue
		}
		if !forceAll && d.shouldSkipCleanupRetry(run.ID, now) {
			continue
		}
		rh := d.resolveRunRexHost(run)
		if !reachableHosts[rh] && d.shouldSkipHostProbe(rh, now, forceAll) {
			continue
		}
		if _, seen := byHost[rh]; !seen {
			hostOrder = append(hostOrder, rh)
		}
		byHost[rh] = append(byHost[rh], run)
	}
	if len(hostOrder) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, rh := range hostOrder {
		hostRuns := byHost[rh]
		rexHost := rh
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, run := range hostRuns {
				if connErr := d.attemptDeferredCleanup(ctx, run.ID, rexHost, reachableHosts[rexHost]); connErr {
					break
				}
			}
		}()
	}
	wg.Wait()
}

func (d *Daemon) attemptDeferredCleanup(ctx context.Context, runID, rexHost string, hostReached bool) bool {
	release, ok := d.tryBackgroundRunOp(runID)
	if !ok {
		return false
	}
	defer release()
	d.pollMu.Lock()
	run, err := d.store.GetRun(runID)
	provisioning := d.provisioning[runID]
	d.pollMu.Unlock()
	if err != nil || provisioning || !run.PendingCleanup || !allowsDeferredCleanup(run.Status) {
		return false
	}

	if blockErr := d.closeRunTerminal(ctx, run); blockErr != nil {
		return d.noteCleanupFailure(run, rexHost, hostReached, blockErr)
	}
	run.RexBlockID = ""
	run.RexWindowID = ""
	if reviewErr := d.closeReviewBlock(ctx, &run); reviewErr != nil {
		return d.noteCleanupFailure(run, rexHost, hostReached, reviewErr)
	}

	wtPath := ""
	if run.PendingWorktreeCleanup {
		wtPath = strings.TrimSpace(run.WorktreePath)
	}
	if wtPath != "" && run.PendingCleanupHead != "" {
		if rerr := d.returnMergedWorktree(ctx, &run); rerr != nil {
			return d.noteCleanupFailure(run, rexHost, hostReached, rerr)
		}
	} else if wtPath != "" {
		if rerr := d.returnWorktreeDirect(ctx, run, wtPath, true); rerr != nil {
			return d.noteCleanupFailure(run, rexHost, hostReached, rerr)
		}
		run.WorktreePath = ""
	}

	d.recordHostReachable(rexHost)
	d.clearCleanupRetry(run.ID)

	run.StatusMsg = strings.NewReplacer(
		offlineCancelledPendingMsg, offlineCancelledStoppedMsg,
		offlineClosedPendingMsg, offlineClosedCleanedMsg,
		offlineReleasedPendingMsg, offlineReleasedStoppedMsg,
	).Replace(stripCleanupErrorSuffix(run.StatusMsg))
	run.PendingCleanup = false
	run.PendingWorktreeCleanup = false
	run.PendingCleanupHead = ""
	fresh, uerr := d.commitRun(run)
	if uerr != nil {
		return false
	}
	now := d.now()
	_ = d.store.AppendEvent(fresh.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     fresh.ID,
		Type:      "cleanup",
		Status:    fresh.Status,
		Message:   "completed deferred remote cleanup after host reconnected",
		Source:    "daemon",
	})
	d.logger.LogRun(fresh.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "recovery",
		RunID:     fresh.ID,
		Host:      fresh.AssignedHost,
		Action:    "recovery.deferred_cleanup",
		Details: map[string]any{
			"rex_host":      rexHost,
			"worktree_path": wtPath,
		},
	})
	d.broadcastEvent("run.updated", &fresh)
	return false
}

func (d *Daemon) noteCleanupFailure(run model.Run, rexHost string, hostReached bool, err error) bool {
	now := d.now()
	unreachable := rex.IsUnreachable(err)
	if unreachable && !hostReached {
		d.recordHostUnreachable(rexHost, now)
	}
	retrying := rex.IsConnectivityError(err)
	if retrying {
		d.recordCleanupRetry(run.ID, rexHost, now)
		run.StatusMsg = appendCleanupErrorSuffix(run.StatusMsg, err)
	} else {
		d.clearCleanupRetry(run.ID)
		retry := "run close"
		switch {
		case run.Status == model.RunAwaitingMerge:
			retry = "run release"
		case run.PendingWorktreeCleanup && run.PendingCleanupHead == "":
			retry += " --force"
		}
		run.StatusMsg = fmt.Sprintf("remote cleanup failed: %s; retry with %s", strings.Join(strings.Fields(err.Error()), " "), retry)
		run.PendingCleanup = false
		run.PendingWorktreeCleanup = false
		run.PendingCleanupHead = ""
	}
	saved, uerr := d.commitRun(run)
	if uerr != nil {
		return unreachable && !hostReached
	}
	if retrying {
		d.broadcastEvent("run.updated", &saved)
		return unreachable && !hostReached
	}
	_ = d.store.AppendEvent(saved.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     saved.ID,
		Type:      "cleanup_failed",
		Status:    saved.Status,
		Message:   saved.StatusMsg,
		Source:    "daemon",
	})
	d.broadcastEvent("run.updated", &saved)
	return false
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
			if !isRemoteRexHost(rexHost) && !interrupted && rex.IsServerDown(err) {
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
	runs, err := d.store.ListRuns(store.RunFilter{})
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

func (d *Daemon) canDeferOfflineClose(run model.Run, err error) bool {
	if err == nil {
		return false
	}
	return run.Status == model.RunDisconnected || isRemoteRexHost(d.resolveRunRexHost(run)) && rex.IsConnectivityError(err)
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
	runs, err := d.store.ListRuns(store.RunFilter{})
	if err != nil {
		return "", fmt.Errorf("check worktree owner: %w", err)
	}
	cleanTarget := filepath.Clean(strings.TrimSpace(wtPath))
	for _, other := range runs {
		if other.ID == run.ID || other.PendingWorktreeCleanup || strings.TrimSpace(other.WorktreePath) == "" {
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
