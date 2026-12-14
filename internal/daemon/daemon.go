package daemon

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/prompt"
	"github.com/Kareeme246/dispatch/internal/resources"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

var lavishSessionURLPattern = regexp.MustCompile(`https?://[^\s"'<>]+/session/[a-zA-Z0-9_-]+`)

type Daemon struct {
	cfg       *config.Config
	store     *store.Store
	runner    execx.Runner
	resources *resources.Client
	rex       *rex.Client
	worktree  *worktree.Manager
	harnesses *harness.Registry
	issues    *issues.Registry
	hosts     *hosts.Manager
	logger    *debuglog.Logger

	mu           sync.RWMutex
	running      bool
	startedAt    time.Time
	lastPollAt   time.Time
	lastSnapshot *model.ResourceSnapshot
	lastHosts    []model.HostMetrics
	resourceErr  string
	subscribers  map[chan ipc.Event]struct{}
	closedSubs   bool

	dispatchMu       sync.Mutex
	schedMu          sync.Mutex
	pollMu           sync.Mutex
	unreachableCount map[string]int
	openedBoards     map[string]bool
	stopOnce         sync.Once
	stopCh           chan struct{}
	tickCh           chan struct{}
	pollCh           chan struct{}
}

func New(cfg *config.Config, st *store.Store, runner execx.Runner) *Daemon {
	if cfg == nil {
		cfg = config.DefaultConfig("")
	}
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	resClient := resources.NewClient(runner)
	rexClient := rex.NewClient(runner)
	wtMgr := worktree.NewManager(runner)
	harnessReg := harness.NewRegistry(cfg, runner)
	issueReg := issues.NewDefaultRegistry(runner, cfg)
	hostsMgr := hosts.NewManager(cfg, runner, rexClient, resClient, harnessReg)
	logger := debuglog.New(debuglog.DaemonLogPath(cfg.BaseDir))

	return &Daemon{
		cfg:              cfg,
		store:            st,
		runner:           runner,
		resources:        resClient,
		rex:              rexClient,
		worktree:         wtMgr,
		harnesses:        harnessReg,
		issues:           issueReg,
		hosts:            hostsMgr,
		logger:           logger,
		subscribers:      make(map[chan ipc.Event]struct{}),
		unreachableCount: make(map[string]int),
		openedBoards:     make(map[string]bool),
		stopCh:           make(chan struct{}),
		tickCh:           make(chan struct{}, 1),
		pollCh:           make(chan struct{}, 1),
	}
}

func (d *Daemon) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.cfg.EnsureDirs(); err != nil {
		return fmt.Errorf("ensure dispatch dirs: %w", err)
	}

	sockPath := d.cfg.SocketPath()
	if _, err := os.Stat(sockPath); err == nil {
		conn, dialErr := net.DialTimeout("unix", sockPath, 500*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return fmt.Errorf("daemon already listening on %s", sockPath)
		}
		if remErr := os.Remove(sockPath); remErr != nil && !errors.Is(remErr, os.ErrNotExist) {
			return fmt.Errorf("remove stale socket %s: %w", sockPath, remErr)
		}
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		d.logger.Log(debuglog.Entry{
			Level:     "error",
			Component: "daemon",
			Action:    "daemon.start",
			Error:     err.Error(),
			Details:   map[string]any{"socket_path": sockPath},
		})
		return fmt.Errorf("listen unix %s: %w", sockPath, err)
	}
	_ = os.Chmod(sockPath, 0o600)

	pidPath := d.cfg.PIDPath()
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		d.logger.Log(debuglog.Entry{
			Level:     "error",
			Component: "daemon",
			Action:    "daemon.start",
			Error:     err.Error(),
			Details:   map[string]any{"pid_path": pidPath},
		})
		return fmt.Errorf("write pid file: %w", err)
	}

	d.mu.Lock()
	d.running = true
	d.startedAt = time.Now().UTC()
	d.closedSubs = false
	d.mu.Unlock()

	d.logger.Log(debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		Action:    "daemon.start",
		Details: map[string]any{
			"pid":         os.Getpid(),
			"socket_path": sockPath,
			"base_dir":    d.cfg.BaseDir,
		},
	})

	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup

	defer func() {
		cancel()
		_ = ln.Close()
		d.closeAllSubscribers()
		wg.Wait()
		d.mu.Lock()
		d.running = false
		d.mu.Unlock()
		_ = os.Remove(sockPath)
		_ = os.Remove(pidPath)
		d.logger.Log(debuglog.Entry{
			Level:     "info",
			Component: "daemon",
			Action:    "daemon.stop",
			Details: map[string]any{
				"pid":         os.Getpid(),
				"socket_path": sockPath,
			},
		})
	}()

	_ = d.reconcileInterruptedRuns(runCtx)

	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-runCtx.Done():
		case <-d.stopCh:
			cancel()
		}
		_ = ln.Close()
		d.closeAllSubscribers()
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		d.schedulerLoop(runCtx)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		d.statusLoop(runCtx)
	}()

	if _, isOS := d.runner.(*execx.OSRunner); isOS {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.watchRexEvents(runCtx, "")
		}()
		seenHosts := make(map[string]bool)
		for _, hc := range d.cfg.Hosts {
			rh := strings.TrimSpace(hc.RexHost)
			if rh == "" || strings.EqualFold(rh, "local") || seenHosts[rh] {
				continue
			}
			seenHosts[rh] = true
			rexHost := rh
			wg.Add(1)
			go func() {
				defer wg.Done()
				d.watchRexEvents(runCtx, rexHost)
			}()
		}
	}

	d.TriggerTick()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if runCtx.Err() != nil || d.isStopped() {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return nil
		}
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			d.handleConn(runCtx, c)
		}(conn)
	}
}

func (d *Daemon) Stop() {
	d.stopOnce.Do(func() {
		close(d.stopCh)
	})
}

func (d *Daemon) isStopped() bool {
	select {
	case <-d.stopCh:
		return true
	default:
		return false
	}
}

func (d *Daemon) TriggerTick() {
	select {
	case d.tickCh <- struct{}{}:
	default:
	}
}

func (d *Daemon) TriggerPoll() {
	select {
	case d.pollCh <- struct{}{}:
	default:
	}
}

func (d *Daemon) schedulerLoop(ctx context.Context) {
	ticker := time.NewTicker(d.cfg.Scheduler.PollDuration())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = d.TickScheduler(ctx)
		case <-d.tickCh:
			_ = d.TickScheduler(ctx)
		}
	}
}

func (d *Daemon) statusLoop(ctx context.Context) {
	ticker := time.NewTicker(d.cfg.Scheduler.StatusPollDuration())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = d.PollStatuses(ctx)
		case <-d.pollCh:
			_ = d.PollStatuses(ctx)
		}
	}
}

func (d *Daemon) watchRexEvents(ctx context.Context, rexHost string) {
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
		if err == nil {
			if startErr := cmd.Start(); startErr == nil {
				scanner := bufio.NewScanner(stdout)
				buf := make([]byte, 0, 64*1024)
				scanner.Buffer(buf, 1024*1024)
				for scanner.Scan() {
					if strings.TrimSpace(scanner.Text()) != "" {
						d.TriggerPoll()
					}
				}
				_ = cmd.Wait()
			}
		}
		if ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (d *Daemon) Status() model.DaemonStatus {
	activeCount := 0
	queuedCount := 0
	if d.store != nil {
		if active, err := d.store.ListActiveRuns(); err == nil {
			activeCount = len(active)
		}
		if queued, err := d.store.ListQueuedRuns(); err == nil {
			queuedCount = len(queued)
		}
	}
	d.mu.RLock()
	st := model.DaemonStatus{
		Running:     d.running,
		PID:         os.Getpid(),
		SocketPath:  d.cfg.SocketPath(),
		StartedAt:   d.startedAt,
		ActiveRuns:  activeCount,
		QueuedRuns:  queuedCount,
		LastPollAt:  d.lastPollAt,
		ResourceErr: d.resourceErr,
	}
	d.mu.RUnlock()
	return st
}

func (d *Daemon) Snapshot() ipc.StateSnapshot {
	st := d.Status()
	var runs []model.Run
	if d.store != nil {
		if list, err := d.store.ListRuns(store.RunFilter{}); err == nil {
			runs = list
		}
	}
	if runs == nil {
		runs = []model.Run{}
	}
	d.mu.RLock()
	hostsCopy := make([]model.HostMetrics, len(d.lastHosts))
	copy(hostsCopy, d.lastHosts)
	resErr := d.resourceErr
	d.mu.RUnlock()

	return ipc.StateSnapshot{
		Daemon:      st,
		Hosts:       hostsCopy,
		Runs:        runs,
		ResourceErr: resErr,
	}
}

func (d *Daemon) DispatchRun(ctx context.Context, req model.DispatchRequest) (model.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req.Project = strings.TrimSpace(req.Project)
	if req.Project == "" {
		return model.Run{}, fmt.Errorf("project is required")
	}
	project, err := d.store.GetProject(req.Project)
	if err != nil {
		return model.Run{}, fmt.Errorf("load project %q: %w", req.Project, err)
	}

	req.IssueID = strings.TrimSpace(req.IssueID)
	if req.IssueID == "" {
		return model.Run{}, fmt.Errorf("issue_id is required")
	}

	req.Source = strings.ToLower(strings.TrimSpace(req.Source))
	if req.Source == "" {
		req.Source = "github"
	}

	if req.Task == "" {
		req.Task = model.TaskImplement
	}
	if !model.ValidTaskType(req.Task) {
		return model.Run{}, fmt.Errorf("invalid task type %q", req.Task)
	}

	if req.Priority == "" {
		req.Priority = model.PriorityNormal
	}
	if !model.ValidPriority(req.Priority) {
		return model.Run{}, fmt.Errorf("invalid priority %q", req.Priority)
	}

	if req.Subagents == "" {
		req.Subagents = model.SubagentsNone
	}
	if !model.ValidSubagentTier(req.Subagents) {
		return model.Run{}, fmt.Errorf("invalid subagent tier %q", req.Subagents)
	}

	req.TargetHost = strings.TrimSpace(req.TargetHost)
	if req.TargetHost == "" {
		req.TargetHost = "auto"
	}

	req.Harness = strings.TrimSpace(req.Harness)
	if req.Harness == "" {
		return model.Run{}, fmt.Errorf("harness is required")
	}
	hc, ok := d.harnesses.Get(req.Harness)
	if !ok {
		return model.Run{}, fmt.Errorf("unknown harness %q", req.Harness)
	}
	if hc.Disabled {
		return model.Run{}, fmt.Errorf("harness %q is disabled", req.Harness)
	}
	req.Model = strings.TrimSpace(req.Model)
	if strings.EqualFold(req.Model, "default") {
		req.Model = ""
	}
	if req.Model == "" && !strings.EqualFold(strings.TrimSpace(hc.DefaultModel), "default") {
		req.Model = strings.TrimSpace(hc.DefaultModel)
	}
	req.Effort = strings.TrimSpace(req.Effort)

	req.DesignHook = strings.TrimSpace(req.DesignHook)
	if (req.Task == model.TaskDesign || req.Task == model.TaskDesignImplement) && req.DesignHook == "" {
		req.DesignHook = d.cfg.Hooks.DefaultDesign
	}

	req.DeliveryMethod = strings.TrimSpace(req.DeliveryMethod)
	if req.DeliveryMethod == "" {
		if req.Task == model.TaskDesign {
			req.DeliveryMethod = req.DesignHook
			if req.DeliveryMethod == "" {
				req.DeliveryMethod = d.cfg.Hooks.DefaultDesign
			}
		} else {
			req.DeliveryMethod = d.cfg.Hooks.DefaultDelivery
		}
	}

	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)

	d.dispatchMu.Lock()
	existing, dupReason, found, derr := d.findDuplicateRun(project.Name, req.Source, req.IssueID, req.Task, req.IdempotencyKey, req.Force)
	d.dispatchMu.Unlock()
	if derr != nil {
		return model.Run{}, fmt.Errorf("check duplicate run: %w", derr)
	}
	if found {
		d.logDeduplicatedRun(existing, dupReason, req)
		return existing, nil
	}

	var detail *model.IssueDetail
	if d.issues != nil {
		if prov, exists := d.issues.Get(req.Source); exists && prov.Available() {
			if fetched, ferr := prov.Get(ctx, project, req.IssueID); ferr == nil && fetched != nil {
				detail = fetched
			}
		}
	}
	req.IssueTitle = strings.TrimSpace(req.IssueTitle)
	if req.IssueTitle == "" && detail != nil {
		req.IssueTitle = strings.TrimSpace(detail.Title)
	}

	d.dispatchMu.Lock()
	existing, dupReason, found, derr = d.findDuplicateRun(project.Name, req.Source, req.IssueID, req.Task, req.IdempotencyKey, req.Force)
	if derr != nil {
		d.dispatchMu.Unlock()
		return model.Run{}, fmt.Errorf("check duplicate run: %w", derr)
	}
	if found {
		d.dispatchMu.Unlock()
		d.logDeduplicatedRun(existing, dupReason, req)
		return existing, nil
	}

	now := time.Now().UTC()
	runID := generateRunID(now, req.Source, req.IssueID)

	run := model.Run{
		ID:             runID,
		IdempotencyKey: req.IdempotencyKey,
		Project:        project.Name,
		Source:         req.Source,
		IssueID:        req.IssueID,
		IssueTitle:     req.IssueTitle,
		Task:           req.Task,
		DesignHook:     req.DesignHook,
		Harness:        req.Harness,
		Model:          req.Model,
		Effort:         req.Effort,
		Subagents:      req.Subagents,
		SubagentsNote:  req.SubagentsNote,
		RequestedHost:  req.TargetHost,
		Priority:       req.Priority,
		DeliveryMethod: req.DeliveryMethod,
		Status:         model.RunQueued,
		StatusMsg:      "queued",
		CreatedAt:      now,
	}

	run, err = d.store.CreateRun(run)
	d.dispatchMu.Unlock()
	if err != nil {
		return model.Run{}, fmt.Errorf("create run: %w", err)
	}

	sysContract := prompt.RenderSystemContract(d.cfg, run)
	taskPrompt := prompt.RenderTaskPrompt(run, detail)
	promptText := prompt.Render(d.cfg, run, detail)
	if err := os.WriteFile(filepath.Join(run.RunDir, "system_prompt.md"), []byte(sysContract), 0o644); err != nil {
		return model.Run{}, fmt.Errorf("write system prompt: %w", err)
	}
	if err := os.WriteFile(filepath.Join(run.RunDir, "task_prompt.md"), []byte(taskPrompt), 0o644); err != nil {
		return model.Run{}, fmt.Errorf("write task prompt: %w", err)
	}
	if _, err := d.store.WritePrompt(run, promptText); err != nil {
		return model.Run{}, fmt.Errorf("write prompt: %w", err)
	}

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "queued",
		Status:    model.RunQueued,
		Message:   "run queued",
		Source:    "daemon",
	})

	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		RunID:     run.ID,
		Host:      run.RequestedHost,
		Action:    "run.queued",
		Details: map[string]any{
			"project":        run.Project,
			"source":         run.Source,
			"issue_id":       run.IssueID,
			"task":           string(run.Task),
			"harness":        run.Harness,
			"model":          run.Model,
			"effort":         run.Effort,
			"priority":       string(run.Priority),
			"design_hook":    run.DesignHook,
			"delivery":       run.DeliveryMethod,
			"requested_host": run.RequestedHost,
		},
	})

	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
	return run, nil
}

func (d *Daemon) findDuplicateRun(projectName, source, issueID string, task model.TaskType, idempotencyKey string, force bool) (model.Run, string, bool, error) {
	runs, err := d.store.ListRuns(store.RunFilter{})
	if err != nil {
		return model.Run{}, "", false, err
	}
	if idempotencyKey != "" {
		for _, r := range runs {
			if r.IdempotencyKey == idempotencyKey {
				return r, "idempotency_key", true, nil
			}
		}
	}
	if !force {
		for _, r := range runs {
			if r.Status.IsTerminal() {
				continue
			}
			if r.Project == projectName && r.Source == source && r.IssueID == issueID && r.Task == task {
				return r, "active_run", true, nil
			}
		}
	}
	return model.Run{}, "", false, nil
}

func (d *Daemon) logDeduplicatedRun(existing model.Run, reason string, req model.DispatchRequest) {
	d.logger.LogRun(existing.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		RunID:     existing.ID,
		Host:      existing.AssignedHost,
		Action:    "run.deduplicated",
		Details: map[string]any{
			"reason":          reason,
			"project":         existing.Project,
			"source":          existing.Source,
			"issue_id":        existing.IssueID,
			"task":            string(existing.Task),
			"status":          string(existing.Status),
			"idempotency_key": req.IdempotencyKey,
		},
	})
}

func (d *Daemon) ReconcileInterruptedRuns(ctx context.Context) error {
	return d.reconcileInterruptedRuns(ctx)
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
		rexHost := strings.TrimSpace(run.RexHost)
		if rexHost == "" && strings.TrimSpace(run.AssignedHost) != "" && !strings.EqualFold(run.AssignedHost, "local") {
			_, rexHost = d.hosts.ResolveTarget(run.AssignedHost)
		}

		blockExists := false
		blockUnreachable := false
		if strings.TrimSpace(run.RexBlockID) != "" {
			blockExists, blockUnreachable, _ = d.rex.BlockExists(ctx, rexHost, run.RexBlockID)
		}

		now := time.Now().UTC()
		if blockExists {
			host := strings.TrimSpace(run.AssignedHost)
			if host == "" {
				host = "local"
			}
			run.Status = model.RunWorking
			if run.StartedAt == nil {
				run.StartedAt = &now
			}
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

		if strings.TrimSpace(run.RexBlockID) != "" && !blockUnreachable {
			run.RexBlockID = ""
			run.RexWindowID = ""
		}
		run.Status = model.RunQueued
		run.StatusMsg = "re-queued after daemon restart"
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
	return nil
}

func (d *Daemon) TickScheduler(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.schedMu.Lock()
	defer d.schedMu.Unlock()

	snapStart := time.Now()
	snap, err := d.resources.Snapshot(ctx)
	resErr := ""
	if err != nil || snap == nil {
		if err != nil {
			resErr = err.Error()
		} else {
			resErr = "empty resource snapshot"
		}
		d.logger.Log(debuglog.Entry{
			Level:      "warn",
			Component:  "scheduler",
			Action:     "resources.snapshot",
			DurationMS: time.Since(snapStart).Milliseconds(),
			Error:      resErr,
			Details: map[string]any{
				"fallback": "local",
			},
		})
		snap = &model.ResourceSnapshot{
			Local: &model.HostMetrics{
				Host:    "local",
				Alias:   "local",
				IsLocal: true,
				Verdict: "free",
				Reason:  "fallback local host",
			},
		}
	}

	activeRuns, err := d.store.ListActiveRuns()
	if err != nil {
		return err
	}
	activeCounts := make(map[string]int)
	for _, r := range activeRuns {
		host := strings.TrimSpace(r.AssignedHost)
		if host == "" {
			host = "local"
		}
		activeCounts[host]++
	}

	hostList := d.hosts.ListAll(ctx, snap, activeCounts)
	d.mu.Lock()
	d.lastSnapshot = snap
	d.lastHosts = hostList
	d.lastPollAt = time.Now().UTC()
	d.resourceErr = resErr
	d.mu.Unlock()

	queued, err := d.store.ListQueuedRuns()
	if err != nil {
		return err
	}

	for _, run := range queued {
		targetHost := run.RequestedHost
		if strings.TrimSpace(run.WorktreePath) != "" && strings.TrimSpace(run.AssignedHost) != "" {
			targetHost = run.AssignedHost
		}
		chosen, reason, ok := resources.SelectHost(snap, targetHost, run.Priority, activeCounts, d.cfg, nil)
		if !ok {
			msg := "queued: " + reason
			if run.StatusMsg != msg {
				d.logger.LogRun(run.RunDir, debuglog.Entry{
					Level:     "info",
					Component: "scheduler",
					RunID:     run.ID,
					Host:      run.RequestedHost,
					Action:    "scheduler.wait",
					Details: map[string]any{
						"requested_host": run.RequestedHost,
						"priority":       string(run.Priority),
						"reason":         reason,
					},
				})
				run.StatusMsg = msg
				if updated, uerr := d.store.UpdateRun(run); uerr == nil {
					run = updated
					d.broadcastEvent("run.updated", &run)
				}
			}
			continue
		}

		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:     "info",
			Component: "scheduler",
			RunID:     run.ID,
			Host:      chosen,
			Action:    "scheduler.select_host",
			Details: map[string]any{
				"requested_host": run.RequestedHost,
				"assigned_host":  chosen,
				"priority":       string(run.Priority),
				"reason":         reason,
			},
		})

		activeCounts[chosen]++
		run.AssignedHost = chosen
		run.Status = model.RunProvisioning
		run.StatusMsg = "provisioning on " + chosen
		if updated, uerr := d.store.UpdateRun(run); uerr == nil {
			run = updated
		}
		_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
			Timestamp: time.Now().UTC(),
			RunID:     run.ID,
			Type:      "provisioning",
			Status:    model.RunProvisioning,
			Message:   reason,
			Source:    "daemon",
		})
		d.broadcastEvent("run.updated", &run)

		if !d.provisionAndStart(ctx, run) {
			activeCounts[chosen]--
			if activeCounts[chosen] < 0 {
				activeCounts[chosen] = 0
			}
		}
	}

	updatedHosts := d.hosts.ListAll(ctx, snap, activeCounts)
	d.mu.Lock()
	d.lastHosts = updatedHosts
	d.mu.Unlock()
	d.broadcastEvent("snapshot", nil)

	return nil
}

func (d *Daemon) provisionAndStart(ctx context.Context, run model.Run) bool {
	provStart := time.Now()
	failRun := func(err error, leased bool, sshTarget, repoPath, wtPath string) bool {
		if leased && wtPath != "" {
			rbStart := time.Now()
			rbErr := d.worktree.Return(ctx, run.AssignedHost, sshTarget, repoPath, wtPath)
			rbLevel := "info"
			rbErrStr := ""
			if rbErr != nil {
				rbLevel = "error"
				rbErrStr = rbErr.Error()
			} else {
				run.WorktreePath = ""
			}
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      rbLevel,
				Component:  "worktree",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "worktree.rollback",
				DurationMS: time.Since(rbStart).Milliseconds(),
				Error:      rbErrStr,
				Details: map[string]any{
					"repo_path":     repoPath,
					"ssh_target":    sshTarget,
					"worktree_path": wtPath,
				},
			})
		}
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "error",
			Component:  "provision",
			RunID:      run.ID,
			Host:       run.AssignedHost,
			Action:     "provision.failed",
			DurationMS: time.Since(provStart).Milliseconds(),
			Error:      err.Error(),
		})
		now := time.Now().UTC()
		run.Status = model.RunFailed
		run.ErrorMsg = err.Error()
		run.StatusMsg = "provision failed"
		run.FinishedAt = &now
		if updated, uerr := d.store.UpdateRun(run); uerr == nil {
			run = updated
		}
		_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
			Timestamp: now,
			RunID:     run.ID,
			Type:      "failed",
			Status:    model.RunFailed,
			Message:   err.Error(),
			Source:    "daemon",
		})
		d.broadcastEvent("run.updated", &run)
		return false
	}

	project, err := d.store.GetProject(run.Project)
	if err != nil {
		return failRun(fmt.Errorf("load project: %w", err), false, "", "", "")
	}

	sshTarget, rexHost := d.hosts.ResolveTarget(run.AssignedHost)
	if rexHost == "" {
		rexHost = strings.TrimSpace(run.RexHost)
	}
	repoPath := worktree.ResolveRepoPath(project, run.AssignedHost, d.cfg)
	branch := buildBranchName(run)

	wtPath := strings.TrimSpace(run.WorktreePath)
	runBranch := strings.TrimSpace(run.Branch)
	if wtPath == "" {
		wtStart := time.Now()
		lease, err := d.worktree.Acquire(ctx, run.AssignedHost, sshTarget, repoPath, branch, "dispatch:"+run.ID)
		if err != nil {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "error",
				Component:  "worktree",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "worktree.acquire",
				DurationMS: time.Since(wtStart).Milliseconds(),
				Error:      err.Error(),
				Details: map[string]any{
					"repo_path":  repoPath,
					"host":       run.AssignedHost,
					"ssh_target": sshTarget,
					"branch":     branch,
				},
			})
			return failRun(fmt.Errorf("acquire worktree: %w", err), false, sshTarget, repoPath, "")
		}

		wtPath = lease.Path
		runBranch = branch
		if lease.Branch != "" {
			runBranch = lease.Branch
		}
		run.WorktreePath = wtPath
		run.Branch = runBranch
		if updated, uerr := d.store.UpdateRun(run); uerr == nil {
			run = updated
		}
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "info",
			Component:  "worktree",
			RunID:      run.ID,
			Host:       run.AssignedHost,
			Action:     "worktree.acquire",
			DurationMS: time.Since(wtStart).Milliseconds(),
			Details: map[string]any{
				"repo_path":     repoPath,
				"host":          run.AssignedHost,
				"ssh_target":    sshTarget,
				"branch":        runBranch,
				"worktree_path": wtPath,
			},
		})
	} else {
		if runBranch == "" {
			runBranch = branch
			run.Branch = runBranch
			if updated, uerr := d.store.UpdateRun(run); uerr == nil {
				run = updated
			}
		}
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:     "info",
			Component: "worktree",
			RunID:     run.ID,
			Host:      run.AssignedHost,
			Action:    "worktree.reuse",
			Details: map[string]any{
				"repo_path":     repoPath,
				"host":          run.AssignedHost,
				"ssh_target":    sshTarget,
				"branch":        runBranch,
				"worktree_path": wtPath,
			},
		})
	}

	promptStart := time.Now()
	localPromptPath := filepath.Join(run.RunDir, "prompt.md")
	localSysPath := filepath.Join(run.RunDir, "system_prompt.md")
	localTaskPath := filepath.Join(run.RunDir, "task_prompt.md")

	if _, statErr := os.Stat(localSysPath); errors.Is(statErr, os.ErrNotExist) {
		sysCopy := run
		sysCopy.Branch = runBranch
		sysCopy.WorktreePath = wtPath
		_ = os.WriteFile(localSysPath, []byte(prompt.RenderSystemContract(d.cfg, sysCopy)), 0o644)
	}
	if _, statErr := os.Stat(localTaskPath); errors.Is(statErr, os.ErrNotExist) {
		localTaskPath = localPromptPath
	}

	sysPromptPath := localSysPath
	taskPromptPath := localTaskPath
	envArtifactDir := run.ArtifactDir
	remoteRunDir := ""
	if sshTarget != "" {
		remoteRunDir = "~/.dispatch/runs/" + sanitizeSlug(run.Project) + "/" + run.ID
		envArtifactDir = remoteRunDir + "/artifacts"

		promptBytes, rerr := os.ReadFile(localPromptPath)
		if rerr != nil {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "error",
				Component:  "provision",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "prompt.sync",
				DurationMS: time.Since(promptStart).Milliseconds(),
				Error:      rerr.Error(),
				Details:    map[string]any{"remote": true, "ssh_target": sshTarget, "local_path": localPromptPath},
			})
			return failRun(fmt.Errorf("read prompt file: %w", rerr), true, sshTarget, repoPath, wtPath)
		}
		if _, serr := d.worktree.SyncPromptToRemote(ctx, sshTarget, remoteRunDir, promptBytes); serr != nil {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "error",
				Component:  "provision",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "prompt.sync",
				DurationMS: time.Since(promptStart).Milliseconds(),
				Error:      serr.Error(),
				Details:    map[string]any{"remote": true, "ssh_target": sshTarget, "remote_run_dir": remoteRunDir, "file": "prompt.md"},
			})
			return failRun(fmt.Errorf("sync prompt to remote: %w", serr), true, sshTarget, repoPath, wtPath)
		}

		sysBytes, rerr := os.ReadFile(localSysPath)
		if rerr != nil {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "error",
				Component:  "provision",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "prompt.sync",
				DurationMS: time.Since(promptStart).Milliseconds(),
				Error:      rerr.Error(),
				Details:    map[string]any{"remote": true, "ssh_target": sshTarget, "local_path": localSysPath},
			})
			return failRun(fmt.Errorf("read system prompt file: %w", rerr), true, sshTarget, repoPath, wtPath)
		}
		syncedSys, serr := d.worktree.SyncFileToRemote(ctx, sshTarget, remoteRunDir, "system_prompt.md", sysBytes)
		if serr != nil {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "error",
				Component:  "provision",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "prompt.sync",
				DurationMS: time.Since(promptStart).Milliseconds(),
				Error:      serr.Error(),
				Details:    map[string]any{"remote": true, "ssh_target": sshTarget, "remote_run_dir": remoteRunDir, "file": "system_prompt.md"},
			})
			return failRun(fmt.Errorf("sync system prompt to remote: %w", serr), true, sshTarget, repoPath, wtPath)
		}
		sysPromptPath = syncedSys

		taskBytes, rerr := os.ReadFile(localTaskPath)
		if rerr != nil {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "error",
				Component:  "provision",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "prompt.sync",
				DurationMS: time.Since(promptStart).Milliseconds(),
				Error:      rerr.Error(),
				Details:    map[string]any{"remote": true, "ssh_target": sshTarget, "local_path": localTaskPath},
			})
			return failRun(fmt.Errorf("read task prompt file: %w", rerr), true, sshTarget, repoPath, wtPath)
		}
		syncedTask, serr := d.worktree.SyncFileToRemote(ctx, sshTarget, remoteRunDir, "task_prompt.md", taskBytes)
		if serr != nil {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "error",
				Component:  "provision",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "prompt.sync",
				DurationMS: time.Since(promptStart).Milliseconds(),
				Error:      serr.Error(),
				Details:    map[string]any{"remote": true, "ssh_target": sshTarget, "remote_run_dir": remoteRunDir, "file": "task_prompt.md"},
			})
			return failRun(fmt.Errorf("sync task prompt to remote: %w", serr), true, sshTarget, repoPath, wtPath)
		}
		taskPromptPath = syncedTask
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "info",
		Component:  "provision",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "prompt.sync",
		DurationMS: time.Since(promptStart).Milliseconds(),
		Details: map[string]any{
			"remote":             sshTarget != "",
			"ssh_target":         sshTarget,
			"remote_run_dir":     remoteRunDir,
			"system_prompt_path": sysPromptPath,
			"task_prompt_path":   taskPromptPath,
			"artifact_dir":       envArtifactDir,
		},
	})

	cmdStart := time.Now()
	dispatchEnv := buildDispatchEnv(run, envArtifactDir, runBranch)
	cmd, err := d.harnesses.BuildInteractiveCommandWithContract(run.Harness, run.Model, run.Effort, sysPromptPath, taskPromptPath, dispatchEnv)
	if err != nil {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "error",
			Component:  "provision",
			RunID:      run.ID,
			Host:       run.AssignedHost,
			Action:     "harness.build_cmd",
			DurationMS: time.Since(cmdStart).Milliseconds(),
			Error:      err.Error(),
			Details: map[string]any{
				"harness": run.Harness,
				"model":   run.Model,
				"effort":  run.Effort,
			},
		})
		return failRun(fmt.Errorf("build harness command: %w", err), true, sshTarget, repoPath, wtPath)
	}
	cmdStr := strings.Join(cmd, " ")
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "info",
		Component:  "provision",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "harness.build_cmd",
		Command:    cmdStr,
		DurationMS: time.Since(cmdStart).Milliseconds(),
		Details: map[string]any{
			"harness": run.Harness,
			"model":   run.Model,
			"effort":  run.Effort,
		},
	})

	sessStart := time.Now()
	sessionID, err := d.rex.EnsureProjectSession(ctx, rexHost, run.Project, wtPath)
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
				"worktree_path": wtPath,
			},
		})
		return failRun(fmt.Errorf("ensure rex session: %w", err), true, sshTarget, repoPath, wtPath)
	}
	run.RexHost = rexHost
	run.RexSessionID = sessionID
	if updated, uerr := d.store.UpdateRun(run); uerr == nil {
		run = updated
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

	if strings.TrimSpace(run.RexBlockID) != "" {
		if exists, _, _ := d.rex.BlockExists(ctx, rexHost, run.RexBlockID); exists {
			now := time.Now().UTC()
			run.Status = model.RunWorking
			if run.StartedAt == nil {
				run.StartedAt = &now
			}
			run.WorktreePath = wtPath
			run.Branch = runBranch
			run.RexHost = rexHost
			run.RexSessionID = sessionID
			run.StatusMsg = "running on " + run.AssignedHost

			if updated, uerr := d.store.UpdateRun(run); uerr == nil {
				run = updated
			}

			_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
				Timestamp: now,
				RunID:     run.ID,
				Type:      "started",
				Status:    model.RunWorking,
				Message:   run.StatusMsg,
				Source:    "daemon",
			})

			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "info",
				Component:  "provision",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "provision.attached",
				DurationMS: time.Since(provStart).Milliseconds(),
				Details: map[string]any{
					"worktree_path": run.WorktreePath,
					"branch":        run.Branch,
					"rex_host":      run.RexHost,
					"session_id":    run.RexSessionID,
					"window_id":     run.RexWindowID,
					"block_id":      run.RexBlockID,
				},
			})

			d.broadcastEvent("run.updated", &run)
			return true
		}
	}

	windowName := buildWindowName(run)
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
		return failRun(fmt.Errorf("open rex agent window: %w", err), true, sshTarget, repoPath, wtPath)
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

	now := time.Now().UTC()
	run.Status = model.RunWorking
	run.StartedAt = &now
	run.WorktreePath = wtPath
	run.Branch = runBranch
	run.RexHost = rexHost
	run.RexSessionID = sessionID
	run.RexWindowID = windowID
	run.RexBlockID = blockID
	run.StatusMsg = "running on " + run.AssignedHost

	if updated, uerr := d.store.UpdateRun(run); uerr == nil {
		run = updated
	}

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "started",
		Status:    model.RunWorking,
		Message:   run.StatusMsg,
		Source:    "daemon",
	})

	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "info",
		Component:  "provision",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "provision.started",
		DurationMS: time.Since(provStart).Milliseconds(),
		Details: map[string]any{
			"worktree_path": run.WorktreePath,
			"branch":        run.Branch,
			"rex_host":      run.RexHost,
			"session_id":    run.RexSessionID,
			"window_id":     run.RexWindowID,
			"block_id":      run.RexBlockID,
		},
	})

	d.broadcastEvent("run.updated", &run)
	return true
}

func (d *Daemon) PollStatuses(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.pollMu.Lock()
	defer d.pollMu.Unlock()

	runs, err := d.store.ListActiveRuns()
	if err != nil {
		return err
	}

	anyTerminal := false
	for _, run := range runs {
		if strings.TrimSpace(run.RexBlockID) == "" {
			continue
		}
		status, statusMsg, app, perr := d.rex.ProgramStatus(ctx, run.RexHost, run.RexBlockID)
		if perr != nil {
			exists, unreachable, _ := d.rex.BlockExists(ctx, run.RexHost, run.RexBlockID)
			if unreachable {
				d.unreachableCount[run.ID]++
				if run.StatusMsg != "reconnecting to rex host..." {
					d.logger.LogRun(run.RunDir, debuglog.Entry{
						Level:     "warn",
						Component: "rex",
						RunID:     run.ID,
						Host:      run.AssignedHost,
						Action:    "rex.unreachable",
						Error:     perr.Error(),
						Details: map[string]any{
							"rex_host":          run.RexHost,
							"block_id":          run.RexBlockID,
							"unreachable_count": d.unreachableCount[run.ID],
						},
					})
					run.StatusMsg = "reconnecting to rex host..."
					if updated, uerr := d.store.UpdateRun(run); uerr == nil {
						run = updated
					}
					d.broadcastEvent("run.updated", &run)
				}
				continue
			}
			if !exists {
				delete(d.unreachableCount, run.ID)
				now := time.Now().UTC()
				run.Status = model.RunFailed
				run.StatusMsg = "rex server restarted - worktree preserved"
				run.ErrorMsg = "rex block no longer exists; worktree preserved for resume"
				run.FinishedAt = &now
				if updated, uerr := d.store.UpdateRun(run); uerr == nil {
					run = updated
				}
				_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
					Timestamp: now,
					RunID:     run.ID,
					Type:      "failed",
					Status:    model.RunFailed,
					Message:   run.ErrorMsg,
					Source:    "daemon",
				})
				d.logger.LogRun(run.RunDir, debuglog.Entry{
					Level:     "error",
					Component: "rex",
					RunID:     run.ID,
					Host:      run.AssignedHost,
					Action:    "rex.server_restarted",
					Error:     run.ErrorMsg,
					Details: map[string]any{
						"rex_host":      run.RexHost,
						"block_id":      run.RexBlockID,
						"worktree_path": run.WorktreePath,
					},
				})
				d.broadcastEvent("run.updated", &run)
				anyTerminal = true
				continue
			}
			continue
		}

		if prevUnreachable := d.unreachableCount[run.ID]; prevUnreachable > 0 {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:     "info",
				Component: "rex",
				RunID:     run.ID,
				Host:      run.AssignedHost,
				Action:    "rex.reconnected",
				Details: map[string]any{
					"rex_host":          run.RexHost,
					"block_id":          run.RexBlockID,
					"unreachable_count": prevUnreachable,
				},
			})
		}
		delete(d.unreachableCount, run.ID)

		statusChanged := status != "" && status != run.Status
		msgChanged := statusMsg != "" && statusMsg != run.StatusMsg
		if statusChanged || msgChanged {
			prevStatus := run.Status
			if status != "" {
				run.Status = status
			}
			if statusMsg != "" {
				run.StatusMsg = statusMsg
			} else if statusChanged {
				run.StatusMsg = string(run.Status)
			}

			now := time.Now().UTC()
			if run.Status.IsTerminal() && run.FinishedAt == nil {
				run.FinishedAt = &now
				anyTerminal = true
			}

			if updated, uerr := d.store.UpdateRun(run); uerr == nil {
				run = updated
			}

			evMsg := run.StatusMsg
			if app != "" && !strings.Contains(evMsg, app) {
				if evMsg != "" {
					evMsg = app + ": " + evMsg
				} else {
					evMsg = app
				}
			}

			_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
				Timestamp: now,
				RunID:     run.ID,
				Type:      "status",
				Status:    run.Status,
				Message:   evMsg,
				Source:    "osc7501",
			})

			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:     "info",
				Component: "osc7501",
				RunID:     run.ID,
				Host:      run.AssignedHost,
				Action:    "osc7501.transition",
				Details: map[string]any{
					"from_status": string(prevStatus),
					"to_status":   string(run.Status),
					"app":         app,
					"message":     evMsg,
				},
			})

			if run.Status == model.RunFinished || run.Status == model.RunBlocked || run.Status == model.RunIdle {
				_, _ = d.store.SyncRunArtifacts(run)
			}

			d.broadcastEvent("run.updated", &run)
		}

		if !run.Status.IsTerminal() && isLavishDesignRun(run) {
			if boardURL := d.detectLavishBoardURL(ctx, run); boardURL != "" {
				key := run.ID + "|" + boardURL
				if !d.openedBoards[key] {
					d.openedBoards[key] = true
					var (
						fwdURL   string
						fwdErr   error
						fwdDurMS int64
					)
					remote := isRemoteRexHost(run.RexHost)
					if remote {
						fwdStart := time.Now()
						fwdURL, fwdErr = d.rex.ForwardOpen(ctx, run.RexHost, boardURL, false)
						fwdDurMS = time.Since(fwdStart).Milliseconds()
					}
					lavishLevel := "info"
					lavishErr := ""
					if fwdErr != nil {
						lavishLevel = "warn"
						lavishErr = fwdErr.Error()
					}
					d.logger.LogRun(run.RunDir, debuglog.Entry{
						Level:      lavishLevel,
						Component:  "lavish",
						RunID:      run.ID,
						Host:       run.AssignedHost,
						Action:     "lavish.board_opened",
						DurationMS: fwdDurMS,
						Error:      lavishErr,
						Details: map[string]any{
							"board_url":     boardURL,
							"forwarded_url": fwdURL,
							"rex_host":      run.RexHost,
							"remote":        remote,
						},
					})
					now := time.Now().UTC()
					run.Status = model.RunBlocked
					run.StatusMsg = "awaiting Lavish review: " + boardURL
					if updated, uerr := d.store.UpdateRun(run); uerr == nil {
						run = updated
					}
					_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
						Timestamp: now,
						RunID:     run.ID,
						Type:      "lavish.board",
						Status:    model.RunBlocked,
						Message:   run.StatusMsg,
						Source:    "daemon",
					})
					_, _ = d.store.SyncRunArtifacts(run)
					d.broadcastEvent("run.updated", &run)
				}
			}
		}
	}

	if anyTerminal {
		d.TriggerTick()
	}
	return nil
}

func (d *Daemon) detectLavishBoardURL(ctx context.Context, run model.Run) string {
	if strings.TrimSpace(run.ArtifactDir) != "" {
		if raw, err := os.ReadFile(filepath.Join(run.ArtifactDir, "board-url.txt")); err == nil {
			if match := lavishSessionURLPattern.FindString(strings.TrimSpace(string(raw))); match != "" {
				return match
			}
		}
	}
	if strings.TrimSpace(run.RexBlockID) != "" {
		if captured, err := d.rex.Capture(ctx, run.RexHost, run.RexBlockID); err == nil {
			matches := lavishSessionURLPattern.FindAllString(captured, -1)
			if len(matches) > 0 {
				return matches[len(matches)-1]
			}
		}
	}
	return ""
}

func isLavishDesignRun(run model.Run) bool {
	if run.Task != model.TaskDesign && run.Task != model.TaskDesignImplement {
		return false
	}
	hook := strings.TrimSpace(run.DesignHook)
	return hook == "" || hook == "lavish-axi"
}

func isRemoteRexHost(rexHost string) bool {
	h := strings.TrimSpace(rexHost)
	return h != "" && !strings.EqualFold(h, "local")
}

func buildDispatchEnv(run model.Run, artifactDir, branch string) map[string]string {
	return map[string]string{
		"DISPATCH_RUN_ID":        run.ID,
		"DISPATCH_PROJECT":       run.Project,
		"DISPATCH_TASK":          string(run.Task),
		"DISPATCH_ARTIFACT_DIR":  artifactDir,
		"DISPATCH_DESIGN_HOOK":   run.DesignHook,
		"DISPATCH_DELIVERY_HOOK": run.DeliveryMethod,
		"DISPATCH_BRANCH":        branch,
	}
}

func (d *Daemon) FocusRun(ctx context.Context, id, viewerBlock string) (ipc.FocusRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	run, err := d.store.GetRun(strings.TrimSpace(id))
	if err != nil {
		return ipc.FocusRunResult{}, err
	}
	if strings.TrimSpace(run.RexSessionID) == "" {
		return ipc.FocusRunResult{}, fmt.Errorf("run %s has no rex session", run.ID)
	}
	res, err := d.rex.FocusRun(ctx, rex.FocusTarget{
		RexHost:     run.RexHost,
		SessionID:   run.RexSessionID,
		WindowID:    run.RexWindowID,
		BlockID:     run.RexBlockID,
		ViewerBlock: strings.TrimSpace(viewerBlock),
	})
	if err != nil {
		return ipc.FocusRunResult{}, err
	}
	if res.BroughtToViewer && (res.SessionID != run.RexSessionID || res.WindowID != run.RexWindowID) {
		run.RexSessionID = res.SessionID
		run.RexWindowID = res.WindowID
		if updated, uerr := d.store.UpdateRun(run); uerr == nil {
			run = updated
			d.broadcastEvent("run.updated", &run)
		}
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:     "info",
			Component: "focus",
			RunID:     run.ID,
			Host:      run.AssignedHost,
			Action:    "focus.brought_to_viewer",
			Details: map[string]any{
				"session_id": run.RexSessionID,
				"window_id":  run.RexWindowID,
				"block_id":   run.RexBlockID,
			},
		})
	}
	return ipc.FocusRunResult{BroughtToViewer: res.BroughtToViewer}, nil
}

func (d *Daemon) CancelRun(ctx context.Context, id string) (model.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	run, err := d.store.GetRun(strings.TrimSpace(id))
	if err != nil {
		return model.Run{}, err
	}
	if run.Status == model.RunCancelled || run.Status == model.RunFinished {
		return run, nil
	}
	if run.Status.IsTerminal() {
		return run, fmt.Errorf("run %s is already %s", run.ID, run.Status)
	}

	wasActive := run.Status.IsActive()
	if wasActive && strings.TrimSpace(run.RexBlockID) != "" {
		closeStart := time.Now()
		closeErr := d.rex.CloseBlock(ctx, run.RexHost, run.RexBlockID)
		if closeErr != nil {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "warn",
				Component:  "rex",
				RunID:      run.ID,
				Host:       run.AssignedHost,
				Action:     "rex.close_block",
				DurationMS: time.Since(closeStart).Milliseconds(),
				Error:      closeErr.Error(),
				Details: map[string]any{
					"rex_host": run.RexHost,
					"block_id": run.RexBlockID,
				},
			})
		}
	}

	now := time.Now().UTC()
	run.Status = model.RunCancelled
	run.StatusMsg = "cancelled"
	run.FinishedAt = &now

	updated, err := d.store.UpdateRun(run)
	if err != nil {
		return model.Run{}, err
	}
	run = updated

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "cancelled",
		Status:    model.RunCancelled,
		Message:   "run cancelled",
		Source:    "daemon",
	})

	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "daemon",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "run.cancelled",
		Details: map[string]any{
			"was_active": wasActive,
			"rex_host":   run.RexHost,
			"block_id":   run.RexBlockID,
		},
	})

	d.broadcastEvent("run.updated", &run)
	if wasActive {
		d.TriggerTick()
	}
	return run, nil
}

func (d *Daemon) CleanupRun(ctx context.Context, id string) (model.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	run, err := d.store.GetRun(strings.TrimSpace(id))
	if err != nil {
		return model.Run{}, err
	}
	if strings.TrimSpace(run.WorktreePath) == "" {
		return run, nil
	}

	project, err := d.store.GetProject(run.Project)
	if err != nil {
		return run, fmt.Errorf("load project: %w", err)
	}

	host := strings.TrimSpace(run.AssignedHost)
	if host == "" {
		host = "local"
	}
	sshTarget, _ := d.hosts.ResolveTarget(host)
	repoPath := worktree.ResolveRepoPath(project, host, d.cfg)

	returnedPath := run.WorktreePath
	retStart := time.Now()
	if err := d.worktree.Return(ctx, host, sshTarget, repoPath, returnedPath); err != nil {
		if !isWorktreeAlreadyReturnedErr(err) {
			d.logger.LogRun(run.RunDir, debuglog.Entry{
				Level:      "error",
				Component:  "worktree",
				RunID:      run.ID,
				Host:       host,
				Action:     "worktree.return",
				DurationMS: time.Since(retStart).Milliseconds(),
				Error:      err.Error(),
				Details: map[string]any{
					"repo_path":     repoPath,
					"ssh_target":    sshTarget,
					"worktree_path": returnedPath,
				},
			})
			return run, err
		}
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "info",
			Component:  "worktree",
			RunID:      run.ID,
			Host:       host,
			Action:     "worktree.return",
			DurationMS: time.Since(retStart).Milliseconds(),
			Error:      err.Error(),
			Details: map[string]any{
				"repo_path":       repoPath,
				"ssh_target":      sshTarget,
				"worktree_path":   returnedPath,
				"already_cleaned": true,
			},
		})
	} else {
		d.logger.LogRun(run.RunDir, debuglog.Entry{
			Level:      "info",
			Component:  "worktree",
			RunID:      run.ID,
			Host:       host,
			Action:     "worktree.return",
			DurationMS: time.Since(retStart).Milliseconds(),
			Details: map[string]any{
				"repo_path":     repoPath,
				"ssh_target":    sshTarget,
				"worktree_path": returnedPath,
			},
		})
	}

	run.WorktreePath = ""
	if run.StatusMsg == "" || !strings.Contains(run.StatusMsg, "cleaned up") {
		run.StatusMsg = "worktree cleaned up"
	}

	updated, err := d.store.UpdateRun(run)
	if err != nil {
		return run, err
	}
	run = updated

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: time.Now().UTC(),
		RunID:     run.ID,
		Type:      "cleanup",
		Status:    run.Status,
		Message:   "returned worktree " + returnedPath,
		Source:    "daemon",
	})

	d.broadcastEvent("run.updated", &run)
	return run, nil
}

func (d *Daemon) ResumeRun(ctx context.Context, id string) (model.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resumeStart := time.Now()
	run, err := d.store.GetRun(strings.TrimSpace(id))
	if err != nil {
		return model.Run{}, err
	}

	rexHost := strings.TrimSpace(run.RexHost)
	if rexHost == "" && strings.TrimSpace(run.AssignedHost) != "" && !strings.EqualFold(run.AssignedHost, "local") {
		_, rexHost = d.hosts.ResolveTarget(run.AssignedHost)
	}

	if strings.TrimSpace(run.RexBlockID) != "" {
		if exists, _, _ := d.rex.BlockExists(ctx, rexHost, run.RexBlockID); exists {
			now := time.Now().UTC()
			run.Status = model.RunWorking
			run.StatusMsg = "already running in rex"
			run.ErrorMsg = ""
			run.FinishedAt = nil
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

	envArtifactDir := run.ArtifactDir
	if isRemoteRexHost(rexHost) {
		envArtifactDir = "~/.dispatch/runs/" + sanitizeSlug(run.Project) + "/" + run.ID + "/artifacts"
	}
	dispatchEnv := buildDispatchEnv(run, envArtifactDir, run.Branch)

	cmdStart := time.Now()
	cmd, err := d.harnesses.BuildResumeCommand(run.Harness, run.Model, run.Effort, dispatchEnv)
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
			"harness": run.Harness,
			"model":   run.Model,
			"effort":  run.Effort,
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

	windowName := buildWindowName(run)
	winStart := time.Now()
	windowID, blockID, err := d.rex.OpenAgentWindow(ctx, rexHost, sessionID, windowName, run.WorktreePath, cmd)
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
				"worktree_path": run.WorktreePath,
			},
		})
		return run, fmt.Errorf("open rex resume window: %w", err)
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

	now := time.Now().UTC()
	run.RexHost = rexHost
	run.RexSessionID = sessionID
	run.RexWindowID = windowID
	run.RexBlockID = blockID
	run.Status = model.RunWorking
	run.StatusMsg = "resumed in preserved worktree"
	run.ErrorMsg = ""
	run.FinishedAt = nil
	if run.StartedAt == nil {
		run.StartedAt = &now
	}

	d.pollMu.Lock()
	delete(d.unreachableCount, run.ID)
	d.pollMu.Unlock()

	updated, err := d.store.UpdateRun(run)
	if err != nil {
		return run, err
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

func (d *Daemon) ReprioritizeRun(ctx context.Context, id string, priority model.Priority) (model.Run, error) {
	if !model.ValidPriority(priority) {
		return model.Run{}, fmt.Errorf("invalid priority %q", priority)
	}
	run, err := d.store.GetRun(strings.TrimSpace(id))
	if err != nil {
		return model.Run{}, err
	}
	if run.Status != model.RunQueued {
		return run, fmt.Errorf("cannot reprioritize run %s in status %s", run.ID, run.Status)
	}

	oldPriority := run.Priority
	run.Priority = priority

	updated, err := d.store.UpdateRun(run)
	if err != nil {
		return model.Run{}, err
	}
	run = updated

	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: time.Now().UTC(),
		RunID:     run.ID,
		Type:      "reprioritized",
		Status:    run.Status,
		Message:   fmt.Sprintf("priority changed from %s to %s", oldPriority, priority),
		Source:    "daemon",
	})

	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
	return run, nil
}

func (d *Daemon) handleConn(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()

	reader := bufio.NewReader(conn)
	line, err := reader.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return
	}
	trimmed := strings.TrimSpace(string(line))
	if trimmed == "" {
		return
	}

	var req ipc.Request
	if err := json.Unmarshal([]byte(trimmed), &req); err != nil {
		writeResponse(conn, ipc.Response{OK: false, Error: "invalid request json: " + err.Error()})
		return
	}

	if req.Method == "subscribe" {
		d.handleSubscribe(ctx, conn)
		return
	}

	resp, shouldStop := d.dispatchRPC(ctx, req)
	if !resp.OK {
		d.logger.Log(debuglog.Entry{
			Level:     "error",
			Component: "ipc",
			Action:    "rpc." + req.Method,
			Error:     resp.Error,
		})
	}
	writeResponse(conn, resp)
	if shouldStop {
		d.Stop()
	}
}

func (d *Daemon) dispatchRPC(ctx context.Context, req ipc.Request) (ipc.Response, bool) {
	switch req.Method {
	case "status":
		return okResponse(d.Status()), false

	case "snapshot":
		return okResponse(d.Snapshot()), false

	case "run.start":
		var params model.DispatchRequest
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.start params: %w", err)), false
		}
		run, err := d.DispatchRun(ctx, params)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(run), false

	case "run.list":
		var params ipc.ListRunsParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return errResponse(fmt.Errorf("invalid run.list params: %w", err)), false
			}
		}
		runs, err := d.store.ListRuns(store.RunFilter{
			Project: params.Project,
			Status:  params.Status,
		})
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(runs), false

	case "run.get":
		var params ipc.RunIDParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.get params: %w", err)), false
		}
		run, err := d.store.GetRun(params.ID)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(run), false

	case "run.focus":
		var params ipc.FocusRunParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.focus params: %w", err)), false
		}
		res, err := d.FocusRun(ctx, params.ID, params.ViewerBlock)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(res), false

	case "run.cancel":
		var params ipc.RunIDParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.cancel params: %w", err)), false
		}
		run, err := d.CancelRun(ctx, params.ID)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(run), false

	case "run.cleanup":
		var params ipc.RunIDParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.cleanup params: %w", err)), false
		}
		run, err := d.CleanupRun(ctx, params.ID)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(run), false

	case "run.resume":
		var params ipc.RunIDParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.resume params: %w", err)), false
		}
		run, err := d.ResumeRun(ctx, params.ID)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(run), false

	case "queue.reprioritize":
		var params ipc.ReprioritizeParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid queue.reprioritize params: %w", err)), false
		}
		run, err := d.ReprioritizeRun(ctx, params.ID, params.Priority)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(run), false

	case "tick":
		if err := d.TickScheduler(ctx); err != nil {
			return errResponse(err), false
		}
		return ipc.Response{OK: true}, false

	case "stop":
		return ipc.Response{OK: true}, true

	default:
		return errResponse(fmt.Errorf("unknown method %q", req.Method)), false
	}
}

func (d *Daemon) handleSubscribe(ctx context.Context, conn net.Conn) {
	ch := d.addSubscriber()
	defer d.removeSubscriber(ch)

	snap := d.Snapshot()
	if err := writeEvent(conn, ipc.Event{Type: "snapshot", Snapshot: &snap}); err != nil {
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeEvent(conn, ev); err != nil {
				return
			}
		}
	}
}

func (d *Daemon) addSubscriber() chan ipc.Event {
	ch := make(chan ipc.Event, 32)
	d.mu.Lock()
	if d.closedSubs {
		close(ch)
	} else {
		d.subscribers[ch] = struct{}{}
	}
	d.mu.Unlock()
	return ch
}

func (d *Daemon) removeSubscriber(ch chan ipc.Event) {
	d.mu.Lock()
	if _, ok := d.subscribers[ch]; ok {
		delete(d.subscribers, ch)
		close(ch)
	}
	d.mu.Unlock()
}

func (d *Daemon) closeAllSubscribers() {
	d.mu.Lock()
	d.closedSubs = true
	for ch := range d.subscribers {
		delete(d.subscribers, ch)
		close(ch)
	}
	d.mu.Unlock()
}

func (d *Daemon) broadcastEvent(eventType string, run *model.Run) {
	d.mu.RLock()
	hasSubs := len(d.subscribers) > 0
	d.mu.RUnlock()
	if !hasSubs {
		return
	}

	snap := d.Snapshot()
	var runCopy *model.Run
	if run != nil {
		c := *run
		runCopy = &c
	}
	ev := ipc.Event{
		Type:     eventType,
		Snapshot: &snap,
		Run:      runCopy,
	}

	d.mu.RLock()
	for ch := range d.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
	d.mu.RUnlock()
}

func okResponse(v any) ipc.Response {
	data, err := json.Marshal(v)
	if err != nil {
		return ipc.Response{OK: false, Error: err.Error()}
	}
	return ipc.Response{OK: true, Data: data}
}

func errResponse(err error) ipc.Response {
	return ipc.Response{OK: false, Error: err.Error()}
}

func writeResponse(conn net.Conn, resp ipc.Response) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = conn.Write(data)
}

func writeEvent(conn net.Conn, ev ipc.Event) error {
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = conn.Write(data)
	return err
}

func generateRunID(now time.Time, source, issueID string) string {
	src := sanitizeToken(source)
	if src == "" {
		src = "issue"
	}
	iss := sanitizeToken(issueID)
	if iss == "" {
		iss = "item"
	}
	return fmt.Sprintf("%s-%s%s-%s", now.UTC().Format("20060102-150405"), src, iss, randomHex4())
}

func randomHex4() string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func buildBranchName(run model.Run) string {
	issueSlug := sanitizeBranchToken(run.IssueID)
	if issueSlug == "" {
		issueSlug = "issue"
	}
	suffix := shortRunSuffix(run.ID)
	return fmt.Sprintf("dispatch/%s-%s", issueSlug, suffix)
}

func buildWindowName(run model.Run) string {
	issueSlug := sanitizeBranchToken(run.IssueID)
	if issueSlug == "" {
		issueSlug = "run"
	}
	if run.Harness != "" {
		return fmt.Sprintf("%s-%s", issueSlug, run.Harness)
	}
	return issueSlug
}

func shortRunSuffix(runID string) string {
	if idx := strings.LastIndex(runID, "-"); idx >= 0 && idx+1 < len(runID) {
		return runID[idx+1:]
	}
	if len(runID) > 6 {
		return runID[len(runID)-6:]
	}
	if runID == "" {
		return randomHex4()
	}
	return runID
}

func sanitizeToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func sanitizeBranchToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func isWorktreeAlreadyReturnedErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"not found",
		"no such",
		"already returned",
		"not leased",
		"does not exist",
		"not a working tree",
		"not a worktree",
		"unknown worktree",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func sanitizeSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "project"
	}
	return out
}
