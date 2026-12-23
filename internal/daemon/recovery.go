package daemon

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/store"
)

const (
	offlineKeepReason       = "remote host is unreachable"
	maxProvisionRetries     = 2
	sleepCheckInterval      = 5 * time.Second
	sleepJumpThreshold      = 30 * time.Second
	hostBackoffBase         = 3 * time.Second
	hostBackoffMax          = 30 * time.Second
	maxCapturedOutputLines  = 30
	maxCapturedOutputBytes  = 600
	lastOutputFileName      = "last_output.txt"
	resumePromptFileName    = "resume_prompt.md"
	offlineClosedPendingMsg = "closed locally while host offline · remote cleanup pending"
	offlineClosedCleanedMsg = "closed locally while host offline · remote cleanup completed"
)

type hostProbeState struct {
	failures    int
	nextProbeAt time.Time
}

type recoveryState struct {
	mu             sync.Mutex
	hostBackoff    map[string]*hostProbeState
	sessionProbeAt map[string]time.Time
	inFlightOps    map[string]string
	wakeGraceUntil time.Time
	watchers       map[string]context.CancelFunc
	watcherCtx     context.Context
	watcherWG      *sync.WaitGroup
	nowFn          func() time.Time
}

func newRecoveryState() *recoveryState {
	return &recoveryState{
		hostBackoff:    make(map[string]*hostProbeState),
		sessionProbeAt: make(map[string]time.Time),
		inFlightOps:    make(map[string]string),
		watchers:       make(map[string]context.CancelFunc),
		nowFn:          time.Now,
	}
}

func (d *Daemon) beginRunOp(runID, op string) (func(), error) {
	id := strings.TrimSpace(runID)
	if id == "" || d.recovery == nil {
		return func() {}, nil
	}
	d.recovery.mu.Lock()
	if existing, busy := d.recovery.inFlightOps[id]; busy {
		d.recovery.mu.Unlock()
		return nil, fmt.Errorf("run %s is already %s; wait for it to finish", id, existing)
	}
	d.recovery.inFlightOps[id] = op
	d.recovery.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			d.recovery.mu.Lock()
			delete(d.recovery.inFlightOps, id)
			d.recovery.mu.Unlock()
		})
	}, nil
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
	prev, had := d.recovery.hostBackoff[rexHost]
	wasDown := had && prev != nil && prev.failures > 0
	delete(d.recovery.hostBackoff, rexHost)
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

func (d *Daemon) sleepWatchLoop(ctx context.Context) {
	ticker := time.NewTicker(sleepCheckInterval)
	defer ticker.Stop()
	lastWall := d.now().Unix()
	lastMono := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			curMono := time.Now()
			curWall := d.now().Unix()
			wallDelta := time.Duration(curWall-lastWall) * time.Second
			monoDelta := curMono.Sub(lastMono)
			lastWall = curWall
			lastMono = curMono
			if wallDelta >= sleepJumpThreshold && wallDelta-monoDelta >= sleepJumpThreshold/2 {
				d.handleWakeJump(wallDelta)
			}
		}
	}
}

func (d *Daemon) initWatchers(ctx context.Context, wg *sync.WaitGroup) {
	if _, isOS := d.runner.(*execx.OSRunner); !isOS {
		return
	}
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
		cmd := exec.CommandContext(ctx, "rex", args...)
		stdout, err := cmd.StdoutPipe()
		sawEvent := false
		if err == nil {
			if startErr := cmd.Start(); startErr == nil {
				scanner := bufio.NewScanner(stdout)
				buf := make([]byte, 0, 64*1024)
				scanner.Buffer(buf, 1024*1024)
				for scanner.Scan() {
					if strings.TrimSpace(scanner.Text()) != "" {
						if !sawEvent {
							sawEvent = true
							backoff = 2 * time.Second
						}
						d.TriggerPoll()
					}
				}
				_ = cmd.Wait()
			}
		}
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
				if connErr := d.attemptDeferredCleanup(ctx, run, rexHost); connErr {
					break
				}
			}
		}()
	}
	wg.Wait()
}

func (d *Daemon) attemptDeferredCleanup(ctx context.Context, run model.Run, rexHost string) bool {
	closedBlockNow := false
	if strings.TrimSpace(run.RexBlockID) != "" {
		if blockErr := d.rex.CloseBlock(ctx, rexHost, run.RexBlockID); blockErr != nil {
			d.recordHostUnreachable(rexHost, d.now())
			return rex.IsConnectivityError(blockErr)
		}
		closedBlockNow = true
	}
	d.closeReviewBlock(ctx, &run)

	wtPath := strings.TrimSpace(run.WorktreePath)
	if wtPath != "" {
		if rerr := d.returnWorktreeDirect(ctx, run, wtPath, true); rerr != nil {
			if closedBlockNow {
				d.pollMu.Lock()
				if fresh, gerr := d.store.GetRun(run.ID); gerr == nil && fresh.PendingCleanup {
					fresh.RexBlockID = ""
					fresh.RexWindowID = ""
					fresh.ReviewBlockID = ""
					_, _ = d.store.UpdateRun(fresh)
				}
				d.pollMu.Unlock()
			}
			d.recordHostUnreachable(rexHost, d.now())
			return rex.IsConnectivityError(rerr)
		}
	}

	d.recordHostReachable(rexHost)

	d.pollMu.Lock()
	fresh, gerr := d.store.GetRun(run.ID)
	if gerr != nil || !fresh.PendingCleanup {
		d.pollMu.Unlock()
		return false
	}
	fresh.PendingCleanup = false
	fresh.RexBlockID = ""
	fresh.RexWindowID = ""
	fresh.ReviewBlockID = ""
	fresh.WorktreePath = ""
	fresh.StatusMsg = offlineClosedCleanedMsg
	updated, uerr := d.store.UpdateRun(fresh)
	d.pollMu.Unlock()
	if uerr != nil {
		return false
	}
	fresh = updated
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

func (d *Daemon) findLiveRunWindow(ctx context.Context, run model.Run, rexHost, sessionID, windowName string) (windowID, blockID string, found bool, unreachable bool) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(windowName) == "" {
		return "", "", false, false
	}
	matches, unreach, err := d.rex.FindWindowsByName(ctx, rexHost, sessionID, windowName)
	if unreach {
		return "", "", false, true
	}
	if err != nil || len(matches) == 0 {
		return "", "", false, false
	}
	owned := d.collectOwnedBlockIDs(run.ID)
	for _, m := range matches {
		if owned[m.BlockID] {
			continue
		}
		alive, exists, blockUnreach, _ := d.rex.BlockProcessAlive(ctx, rexHost, m.BlockID)
		if blockUnreach {
			return "", "", false, true
		}
		if exists && alive {
			return m.WindowID, m.BlockID, true, false
		}
		if exists && !alive {
			_ = d.rex.CloseBlock(ctx, rexHost, m.BlockID)
		}
	}
	return "", "", false, false
}

func (d *Daemon) canDeferOfflineClose(run model.Run, err error) bool {
	if !rex.IsConnectivityError(err) {
		return false
	}
	return isRemoteRexHost(run.RexHost) || run.Status == model.RunDisconnected
}
