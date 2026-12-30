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
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/delivery"
	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/hosts"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/issues"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/resources"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/usage"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

type Daemon struct {
	cfg       *config.Config
	store     *store.Store
	runner    execx.Runner
	resources *resources.Client
	rex       *rex.Client
	worktree  *worktree.Manager
	delivery  *delivery.Checker
	harnesses *harness.Registry
	usage     *usage.Reader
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
	draftMu          sync.Mutex
	schedMu          sync.Mutex
	placement        placementState
	pollMu           sync.Mutex
	unreachableCount map[string]int
	provisioning     map[string]bool
	openedBoards     map[string]bool
	lavishCache      lavishStateCache
	actions          *actionState
	recovery         *recoveryState
	links            *linkSet
	stopOnce         sync.Once
	stopCh           chan struct{}
	tickCh           chan struct{}
	pollCh           chan struct{}
	eventCh          chan struct{}
	deliveryCh       chan string
	sandboxSettings  func() (config.SandboxConfig, error)
	sandboxes        *sandboxState
	boards           *sandboxBoardState
	userHome         func() (string, error)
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
	issueReg := issues.NewDefaultRegistry(runner, cfg, st)
	hostsMgr := hosts.NewManager(cfg, runner, rexClient, resClient, harnessReg)
	logger := debuglog.New(debuglog.DaemonLogPath(cfg.BaseDir))

	d := &Daemon{
		cfg:              cfg,
		store:            st,
		runner:           runner,
		resources:        resClient,
		rex:              rexClient,
		worktree:         wtMgr,
		delivery:         newDeliveryChecker(cfg, runner, issueReg),
		harnesses:        harnessReg,
		usage:            usage.NewReader(harnessReg, runner),
		issues:           issueReg,
		hosts:            hostsMgr,
		logger:           logger,
		subscribers:      make(map[chan ipc.Event]struct{}),
		unreachableCount: make(map[string]int),
		openedBoards:     make(map[string]bool),
		actions:          newActionState(),
		recovery:         newRecoveryState(),
		links:            newLinkSet(cfg, runner),
		stopCh:           make(chan struct{}),
		tickCh:           make(chan struct{}, 1),
		pollCh:           make(chan struct{}, 1),
		eventCh:          make(chan struct{}, 1),
		deliveryCh:       make(chan string, 64),
		sandboxSettings:  func() (config.SandboxConfig, error) { return config.ReadSandbox(cfg.BaseDir) },
		userHome:         os.UserHomeDir,
	}
	d.sandboxes = newSandboxState(runner, func() (config.SandboxConfig, error) { return d.sandboxSettings() })
	d.boards = newSandboxBoardState(cfg.BaseDir)
	return d
}

func (d *Daemon) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.cfg.EnsureDirs(); err != nil {
		return fmt.Errorf("ensure dispatch dirs: %w", err)
	}

	lock, err := acquireInstanceLock(ctx, d.cfg.LockPath(), daemonLockWait)
	if err != nil {
		return err
	}
	defer lock.Release()

	sockPath := d.cfg.SocketPath()
	ln, sockInfo, err := bindOwnedSocket(sockPath)
	if err != nil {
		d.logger.Log(debuglog.Entry{
			Level:     "error",
			Component: "daemon",
			Action:    "daemon.start",
			Error:     err.Error(),
			Details:   map[string]any{"socket_path": sockPath},
		})
		return err
	}

	pidPath := d.cfg.PIDPath()
	pidInfo, err := writeOwnedPIDFile(d.cfg.BaseDir, pidPath)
	if err != nil {
		_ = ln.Close()
		removeOwnedFile(sockPath, sockInfo)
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
	d.setSandboxBoardContext(runCtx)
	var wg sync.WaitGroup

	defer func() {
		cancel()
		_ = ln.Close()
		d.closeAllSubscribers()
		wg.Wait()
		d.sandboxes.work.Wait()
		d.closeSandboxBoards()
		d.mu.Lock()
		d.running = false
		d.mu.Unlock()
		removeOwnedFile(sockPath, sockInfo)
		removeOwnedFile(pidPath, pidInfo)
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
	d.migrateLegacyRuns()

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

	wg.Add(3)
	go func() {
		defer wg.Done()
		d.statusLoop(runCtx)
	}()
	go func() {
		defer wg.Done()
		d.deliveryLoop(runCtx)
	}()
	go func() {
		defer wg.Done()
		d.sleepWatchLoop(runCtx)
	}()

	defer d.closeForwards()
	d.startLinks(runCtx)
	defer d.stopLinks()
	d.initWatchers(runCtx, &wg)

	d.TriggerTick()
	d.TriggerPoll()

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

func (d *Daemon) statusLoop(ctx context.Context) {
	ticker := time.NewTicker(d.cfg.Scheduler.StatusPollDuration())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = d.pollStatuses(ctx, false)
		case <-d.eventCh:
			_ = d.pollStatuses(ctx, false)
		case <-d.pollCh:
			_ = d.pollStatuses(ctx, true)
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

	runs = d.shownRuns(runs)
	return ipc.StateSnapshot{
		Daemon:      st,
		Hosts:       d.describeLinks(hostsCopy),
		Runs:        runs,
		ResourceErr: resErr,
	}
}

func (d *Daemon) DispatchRun(ctx context.Context, req model.DispatchRequest) (model.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if d.cfg.IsServer() {
		return model.Run{}, errServerRole
	}
	req.Project = strings.TrimSpace(req.Project)
	if req.Project == "" {
		return model.Run{}, fmt.Errorf("project is required")
	}
	project, err := d.store.GetProject(req.Project)
	if err != nil {
		return model.Run{}, fmt.Errorf("load project %q: %w", req.Project, err)
	}
	project = d.withCurrentRemote(ctx, project)

	resolvedIssues, draft, err := d.dispatchTargets(&req)
	if err != nil {
		return model.Run{}, err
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
	if err := d.checkTargetCanClone(project, req.TargetHost); err != nil {
		return model.Run{}, err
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
	req.Model, req.Effort, err = d.harnesses.ResolveModelEffort(req.Harness, hc, req.Model, req.Effort)
	if err != nil {
		return model.Run{}, err
	}

	sandbox, err := d.sandboxForNewRun(project, &req)
	if err != nil {
		return model.Run{}, err
	}

	req.DesignHook = strings.TrimSpace(req.DesignHook)
	if (req.Task == model.TaskDesign || req.Task == model.TaskDesignImplement) && req.DesignHook == "" {
		req.DesignHook = d.cfg.Hooks.DefaultDesign
	}

	if err := d.normalizeDelivery(&req); err != nil {
		return model.Run{}, err
	}

	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)

	if draft != nil {
		d.draftMu.Lock()
		defer d.draftMu.Unlock()
		created, existing, err := d.createDraftIssue(ctx, project, &req, *draft)
		if err != nil {
			return model.Run{}, err
		}
		if existing != nil {
			return *existing, nil
		}
		resolvedIssues = created
	}

	d.dispatchMu.Lock()
	existing, dupReason, found, derr := d.findDuplicateRun(project.Name, req.Issues, req.Task, req.IdempotencyKey, req.Force)
	d.dispatchMu.Unlock()
	if derr != nil {
		return model.Run{}, fmt.Errorf("check duplicate run: %w", derr)
	}
	if found {
		d.logDeduplicatedRun(existing, dupReason, req)
		return existing, nil
	}

	runIssues, details := d.fetchDispatchIssues(ctx, project, resolvedIssues, &req)

	d.dispatchMu.Lock()
	existing, dupReason, found, derr = d.findDuplicateRun(project.Name, runIssues, req.Task, req.IdempotencyKey, req.Force)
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

	masterID, err := d.cfg.MasterID()
	if err != nil {
		d.dispatchMu.Unlock()
		return model.Run{}, fmt.Errorf("load master ID: %w", err)
	}

	run := model.Run{
		ID:               runID,
		MasterID:         masterID,
		Repo:             project.RunRepo(),
		Force:            req.Force,
		IdempotencyKey:   req.IdempotencyKey,
		Project:          project.Name,
		Source:           req.Source,
		IssueID:          req.IssueID,
		IssueTitle:       req.IssueTitle,
		Issues:           runIssues,
		Task:             req.Task,
		DesignHook:       req.DesignHook,
		Harness:          req.Harness,
		HarnessSessionID: d.harnesses.NewSessionID(req.Harness),
		Model:            req.Model,
		Effort:           req.Effort,
		Subagents:        req.Subagents,
		Context:          req.AdditionalContext(),
		RequestedHost:    req.TargetHost,
		Priority:         req.Priority,
		DeliveryMethod:   req.DeliveryMethod,
		ReviewMethod:     req.ReviewMethod,
		MergePolicy:      req.MergePolicy,
		SplitReviewBlock: d.resolveSplitReviewBlock(req),
		Sandbox:          sandbox,
		Status:           model.RunQueued,
		StatusMsg:        "queued",
		CreatedAt:        now,
	}

	run.HookPrompts = d.chosenHookPrompts(run)
	run, err = d.createQueuedRun(run, details)
	d.dispatchMu.Unlock()
	if err != nil {
		return model.Run{}, err
	}

	d.broadcastEvent("run.updated", &run)
	d.TriggerTick()
	return run, nil
}

func (d *Daemon) ReconcileInterruptedRuns(ctx context.Context) error {
	return d.reconcileInterruptedRuns(ctx)
}

func (d *Daemon) provisionAndStart(ctx context.Context, run model.Run) bool {
	defer d.trackProvisioning(run.ID)()
	provStart := time.Now()
	hasPriorWork := strings.TrimSpace(run.WorktreePath) != "" && strings.TrimSpace(run.StopReason) != ""
	failRun := func(err error, leased bool, repoPath, wtPath string) bool {
		if d.maybeRetryProvisionError(ctx, &run, err) {
			return false
		}
		if leased && wtPath != "" {
			rbStart := time.Now()
			rbErr := d.closeRunPanes(ctx, &run)
			if rbErr == nil {
				rbErr = d.worktree.Return(ctx, repoPath, wtPath)
			}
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
					"worktree_path": wtPath,
				},
			})
		} else if wtPath != "" {
			_ = d.closeRunPanes(ctx, &run)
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
		if !leased && hasPriorWork {
			run.Status = model.RunParked
			run.StatusMsg = "provision failed · " + run.WorkspaceKept()
			run.FinishedAt = nil
		}
		if !d.saveProvisioning(&run) {
			return d.abortCancelledProvision(ctx, run, repoPath, run.WorktreePath, strings.TrimSpace(run.RexHost), "", hasPriorWork)
		}
		_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
			Timestamp: now,
			RunID:     run.ID,
			Type:      "failed",
			Status:    run.Status,
			Message:   err.Error(),
			Source:    "daemon",
		})
		d.broadcastEvent("run.updated", &run)
		return false
	}

	provider, err := run.SandboxProvider()
	if err != nil {
		return failRun(err, false, "", "")
	}
	switch provider {
	case model.SandboxNone:
	case model.SandboxDocker, model.SandboxOpenShell, model.SandboxTart:
		return d.provisionInSandbox(ctx, run)
	default:
		return failRun(fmt.Errorf("unknown sandbox provider %q", provider), false, "", "")
	}
	project, err := d.runProject(run)
	if err != nil {
		return failRun(err, false, "", "")
	}

	_, rexHost := d.hosts.ResolveTarget(run.AssignedHost)
	if rexHost == "" {
		rexHost = strings.TrimSpace(run.RexHost)
	}
	repoPath := worktree.ExpandHome(project.LocalPath)
	branch := buildBranchName(run)

	wtPath := strings.TrimSpace(run.WorktreePath)
	runBranch := strings.TrimSpace(run.Branch)
	if wtPath == "" {
		lease, err := d.acquireRunWorktree(ctx, run, project, repoPath, branch)
		if err != nil {
			return failRun(err, false, repoPath, "")
		}

		wtPath, runBranch = recordWorktreeLease(&run, lease, d.now())
		if !d.saveProvisioning(&run) {
			return d.abortCancelledProvision(ctx, run, repoPath, wtPath, rexHost, "", hasPriorWork)
		}
	} else {
		if runBranch == "" {
			runBranch = branch
			run.Branch = runBranch
			if !d.saveProvisioning(&run) {
				return d.abortCancelledProvision(ctx, run, repoPath, wtPath, rexHost, "", hasPriorWork)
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
				"branch":        runBranch,
				"worktree_path": wtPath,
			},
		})
	}

	promptStart := time.Now()
	localPromptPath := filepath.Join(run.RunDir, "prompt.md")
	localSysPath := filepath.Join(run.RunDir, "system_prompt.md")
	localTaskPath := filepath.Join(run.RunDir, "task_prompt.md")

	sysCopy := run
	sysCopy.Branch = runBranch
	sysCopy.WorktreePath = wtPath
	localTaskPath = d.ensureProvisionPrompts(ctx, project, sysCopy, localSysPath, localTaskPath, localPromptPath)

	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      "info",
		Component:  "provision",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "prompt.render",
		DurationMS: time.Since(promptStart).Milliseconds(),
		Details: map[string]any{
			"system_prompt_path": localSysPath,
			"task_prompt_path":   localTaskPath,
			"artifact_dir":       run.ArtifactDir,
		},
	})

	cmdStart := time.Now()
	finishScript := prepareFinishScript(run)
	cmd, err := d.buildRunProvisionCommand(ctx, &run, project, run.ArtifactDir, runBranch, finishScript, localSysPath, localTaskPath)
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
		return failRun(fmt.Errorf("build harness command: %w", err), !hasPriorWork, repoPath, wtPath)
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
		return failRun(fmt.Errorf("ensure rex session: %w", err), !hasPriorWork, repoPath, wtPath)
	}
	run.RexHost = rexHost
	run.RexSessionID = sessionID
	if !d.saveProvisioning(&run) {
		return d.abortCancelledProvision(ctx, run, repoPath, wtPath, rexHost, "", hasPriorWork)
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
			run.StatusMsg = d.onHost("running", run.AssignedHost)

			if !d.saveProvisioning(&run) {
				return d.abortCancelledProvision(ctx, run, repoPath, wtPath, rexHost, run.RexBlockID, hasPriorWork)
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

	windowID, blockID, _, err := d.openOrAttachAgentWindow(ctx, run, rexHost, sessionID, wtPath, cmd, cmdStr, run.ProvisionAttempts > 0 || run.StopReason != "")
	if err != nil {
		return failRun(fmt.Errorf("open rex agent window: %w", err), !hasPriorWork, repoPath, wtPath)
	}

	now := time.Now().UTC()
	clearRecoveryFields(&run)
	run.Status = model.RunWorking
	run.StartedAt = &now
	run.LastSeenAt = &now
	run.WorktreePath = wtPath
	run.Branch = runBranch
	run.RexHost = rexHost
	run.RexSessionID = sessionID
	recordAgentBlock(&run, windowID, blockID)
	run.StatusMsg = d.onHost("running", run.AssignedHost)

	if !d.saveProvisioning(&run) {
		return d.abortCancelledProvision(ctx, run, repoPath, wtPath, rexHost, blockID, hasPriorWork)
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

	if req.MasterID != "" {
		resp := d.serveMaster(ctx, conn, req)
		if !resp.OK {
			d.logger.Log(debuglog.Entry{Level: "warn", Component: "ipc", Action: "rpc." + req.Method, Error: resp.Error})
		}
		writeResponseWithin(conn, resp, masterReplyTimeout)
		return
	}

	switch req.Method {
	case "subscribe":
		d.handleSubscribe(ctx, conn)
		return
	case "run.shell":
		d.handleShell(ctx, conn, reader, req)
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
	if resp, handled := d.serverAdmin(ctx, req); handled {
		return resp, false
	}
	if resp, forwarded := d.forwardCommand(ctx, req); forwarded {
		return resp, false
	}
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
		return okResponse(d.shownRuns(runs)), false

	case "run.sync_files":
		return serve(req, func(p ipc.RunIDParams) (struct{}, error) { return struct{}{}, d.syncRunFiles(ctx, p.ID) }), false

	case "run.get":
		var params ipc.RunIDParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.get params: %w", err)), false
		}
		run, err := d.store.GetRun(params.ID)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(d.shown(run)), false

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
		return okResponse(d.shown(run)), false

	case "run.cleanup":
		var params ipc.CleanupRunParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.cleanup params: %w", err)), false
		}
		run, err := d.CleanupRunWithOptions(ctx, params)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(d.shown(run)), false

	case "run.resume":
		var params ipc.RunIDParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return errResponse(fmt.Errorf("invalid run.resume params: %w", err)), false
		}
		run, err := d.ResumeRun(ctx, params.ID)
		if err != nil {
			return errResponse(err), false
		}
		return okResponse(d.shown(run)), false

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
		return d.dispatchSessionRPC(ctx, req)
	}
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
	if run.IsMultiIssue() {
		return buildMultiBranchName(issueSlug, run.AdditionalIssueCount(), suffix)
	}
	return fmt.Sprintf("dispatch/%s-%s", issueSlug, suffix)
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
