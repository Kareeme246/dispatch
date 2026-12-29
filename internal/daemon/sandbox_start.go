package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/harness"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
	"github.com/Kareeme246/dispatch/internal/sandbox"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

const boxCloneLimit = 15 * time.Minute

var errStartOver = errors.New("the run changed while it was starting")

type sandboxStartError struct{ cause error }

func (e *sandboxStartError) Error() string { return e.cause.Error() }
func (e *sandboxStartError) Unwrap() error { return e.cause }

func retryableStart(err error) bool {
	var start *sandboxStartError
	return rex.IsConnectivityError(err) || errors.As(err, &start)
}

func (d *Daemon) provisionInSandbox(ctx context.Context, run model.Run) bool {
	started := d.now()
	name, err := d.sandboxName(run)
	if err != nil {
		return d.failSandboxStart(ctx, run, err)
	}
	if run.Branch == "" {
		run.Branch = buildBranchName(run)
		if !d.saveProvisioning(&run) {
			return d.abandonSandboxStart(ctx, run)
		}
	}
	saved, err := d.updateSandbox(run.ID, func(s *model.RunSandbox) { s.Name = name })
	if err != nil {
		return d.failSandboxStart(ctx, run, fmt.Errorf("record the sandbox: %w", err))
	}
	run.Sandbox = saved.Sandbox
	b, err := d.boxOf(run)
	if err != nil {
		return d.failSandboxStart(ctx, run, err)
	}
	err = b.locked(ctx, func() error {
		if b.run.Status != model.RunProvisioning {
			return errStartOver
		}
		run = b.run
		build := d.firstLaunch
		if b.run.Sandbox.Launched {
			build = d.resumeLaunch
		}
		return d.startAgentInBox(ctx, b, &run, build)
	})
	if errors.Is(err, errStartOver) {
		return d.abandonSandboxStart(ctx, run)
	}
	if err != nil {
		return d.failSandboxStart(ctx, run, err)
	}
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: d.now(), RunID: run.ID, Type: "started", Status: model.RunWorking, Message: run.StatusMsg, Source: "daemon",
	})
	b.log("provision.started", nil, map[string]any{
		"branch": run.Branch, "session_id": run.RexSessionID, "block_id": run.RexBlockID, "duration_ms": d.now().Sub(started).Milliseconds(),
	})
	d.broadcastEvent("run.updated", &run)
	return true
}

type boxLaunch func(ctx context.Context, b *box, run *model.Run, view model.Run) ([]string, error)

func (d *Daemon) startAgentInBox(ctx context.Context, b *box, run *model.Run, build boxLaunch) error {
	project, err := d.runProject(*run)
	if err != nil {
		return err
	}
	if _, err := cloneURL(project); err != nil {
		return err
	}
	if err := d.closeRunPanes(ctx, run); err != nil {
		return err
	}
	clearPaneIDs(run)
	run.RexHost = ""
	run.RexSessionID, err = d.rex.EnsureProjectSession(ctx, "", run.Project, sessionDir(project, *run))
	if err != nil {
		return fmt.Errorf("ensure rex session: %w", err)
	}
	if !d.saveIfStatus(run, run.Status) {
		return errStartOver
	}
	if err := d.prepareBox(ctx, b, project); err != nil {
		return err
	}
	run.Sandbox = b.run.Sandbox
	view := *run
	view.WorktreePath, view.ArtifactDir, view.SplitReviewBlock = b.repo(), b.artifacts(), false
	cmd, err := build(ctx, b, run, view)
	if err != nil {
		return err
	}
	startID := newStartID()
	agent, err := d.harnesses.SandboxAgent(run.Harness)
	if err != nil {
		return err
	}
	files, err := d.boxFiles(*run, agent, boxLaunchScript(startID, cmd))
	if err != nil {
		return err
	}
	packed, err := sandbox.Pack(files)
	if err != nil {
		return err
	}
	stage := "new"
	if b.run.Sandbox.Launched {
		stage = "kept"
	}
	unpackCtx, cancel := context.WithTimeout(ctx, boxCommandLimit)
	defer cancel()
	if _, _, err := b.tool.Exec(unpackCtx, b.run.Sandbox.Name, packed, "sh", "-c", unpackBoxScript, "unpack", stage); err != nil {
		return &sandboxStartError{fmt.Errorf("copy the prompts into the sandbox: %w", err)}
	}
	terminal, err := b.tool.TerminalCommand(b.run.Sandbox.Name, "sh", path.Join(b.run.Sandbox.Home, boxRunDir, "launch.sh"), startID)
	if err != nil {
		return err
	}
	if err := b.update(func(s *model.RunSandbox) { s.Launched = true }); err != nil {
		return err
	}
	if fresh, err := d.store.GetRun(run.ID); err != nil || fresh.Status != run.Status {
		return errStartOver
	}
	windowID, blockID, _, err := d.openOrAttachAgentWindow(ctx, *run, "", run.RexSessionID, run.RunDir, terminal, strings.Join(terminal, " "), false)
	if err != nil {
		return &sandboxStartError{fmt.Errorf("open rex agent window: %w", err)}
	}
	now := d.now()
	wanted := run.Status
	clearRecoveryFields(run)
	recordAgentBlock(run, windowID, blockID)
	run.Sandbox = b.run.Sandbox
	run.Status = model.RunWorking
	run.StatusMsg = d.onHost("running", d.runHost(*run)) + " in a sandbox"
	run.ErrorMsg = ""
	run.FinishedAt = nil
	run.LastSeenAt = &now
	if run.StartedAt == nil {
		run.StartedAt = &now
	}
	if !d.saveIfStatus(run, wanted) {
		return errStartOver
	}
	d.ensureSandboxBoardBridge(*run)
	return nil
}

func sessionDir(project model.Project, run model.Run) string {
	if dir := worktree.ExpandHome(project.LocalPath); dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return run.RunDir
}

func (d *Daemon) prepareBox(ctx context.Context, b *box, project model.Project) error {
	url, err := cloneURL(project)
	if err != nil {
		return err
	}
	branchFrom := "new"
	if b.run.Sandbox.Launched {
		branchFrom = "pushed"
	}
	if err := b.restart(ctx, false); err != nil {
		return &sandboxStartError{fmt.Errorf("start the sandbox: %w", err)}
	}
	user, email := d.gitIdentity(ctx)
	cloneCtx, cancel := context.WithTimeout(ctx, boxCloneLimit)
	defer cancel()
	out, code, err := b.tool.Exec(cloneCtx, b.run.Sandbox.Name, nil, "sh", "-c", prepareBoxScript, "prepare", url, b.run.Branch, user, email, branchFrom)
	if code == 3 && branchFrom == "pushed" {
		return fmt.Errorf("the work of run %s is gone: %w", b.run.ID, err)
	}
	if err != nil {
		return &sandboxStartError{fmt.Errorf("clone %s/%s in the sandbox: %w", project.Owner, project.Repo, err)}
	}
	home := strings.TrimSpace(string(out))
	if !boxHome.MatchString(home) {
		return fmt.Errorf("the sandbox reported an unusable home directory %.80q", home)
	}
	return b.update(func(s *model.RunSandbox) { s.Home = home })
}

func (d *Daemon) gitIdentity(ctx context.Context) (name, email string) {
	read := func(key string) string {
		out, _, err := d.runner.Run(ctx, "/", "git", "config", "--global", "--get", key)
		value := strings.TrimSpace(string(out))
		if err != nil || strings.ContainsAny(value, "\r\n\x00") {
			return ""
		}
		return value
	}
	return read("user.name"), read("user.email")
}

func (d *Daemon) firstLaunch(ctx context.Context, b *box, run *model.Run, view model.Run) ([]string, error) {
	registry, err := d.harnesses.ForSandbox(run.Harness)
	if err != nil {
		return nil, err
	}
	project, err := d.runProject(*run)
	if err != nil {
		return nil, err
	}
	if run.HarnessSessionID == "" {
		run.HarnessSessionID = d.harnesses.NewSessionID(run.Harness)
		if !d.saveProvisioning(run) {
			return nil, errStartOver
		}
	}
	view.HarnessSessionID = run.HarnessSessionID
	task := d.ensureProvisionPrompts(ctx, project, view,
		filepath.Join(run.RunDir, "system_prompt.md"), filepath.Join(run.RunDir, "task_prompt.md"), filepath.Join(run.RunDir, "prompt.md"))
	return registry.BuildInteractiveCommandWithOptions(run.Harness, run.Model, run.Effort, harness.InteractiveOptions{
		SystemPromptFile: b.runFile("system_prompt.md"),
		TaskPromptFile:   b.runFile(filepath.Base(task)),
		Env:              d.boxEnv(view, project, b),
		SessionID:        run.HarnessSessionID,
		LogFile:          d.boxLogFile(*run, b),
	})
}

func (d *Daemon) resumeLaunch(_ context.Context, b *box, run *model.Run, view model.Run) ([]string, error) {
	registry, err := d.harnesses.ForSandbox(run.Harness)
	if err != nil {
		return nil, err
	}
	project, err := d.runProject(*run)
	if err != nil {
		return nil, err
	}
	view.HarnessSessionID = run.HarnessSessionID
	opts := d.prepareResumePromptFiles(view)
	for _, file := range []*string{&opts.RecoveryPromptFile, &opts.SystemPromptFile, &opts.TaskPromptFile} {
		if *file != "" {
			*file = b.runFile(filepath.Base(*file))
		}
	}
	opts.SessionID = run.HarnessSessionID
	opts.LogFile = d.boxLogFile(*run, b)
	return registry.BuildResumeCommandWithRecovery(run.Harness, run.Model, run.Effort, d.boxEnv(view, project, b), opts)
}

func (b *box) runFile(name string) string { return path.Join(b.run.Sandbox.Home, boxRunDir, name) }

func (d *Daemon) boxLogFile(run model.Run, b *box) string {
	if d.harnesses.AdapterFor(run.Harness) != "agy" {
		return ""
	}
	return b.runFile(agyLogFileName)
}

func (d *Daemon) boxEnv(view model.Run, project model.Project, b *box) map[string]string {
	return d.buildRunDispatchEnv(view, project, view.ArtifactDir, view.Branch, b.runFile("finish.sh"))
}

func (d *Daemon) failSandboxStart(ctx context.Context, run model.Run, cause error) bool {
	d.forgetReadiness(run.Sandbox.Provider)
	d.resetUnusedSandbox(ctx, run)
	if d.maybeRetryProvisionError(ctx, &run, cause) {
		return false
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level: "error", Component: "provision", RunID: run.ID, Host: run.AssignedHost, Action: "provision.failed", Error: cause.Error(),
	})
	paneErr := d.closeRunPanes(ctx, &run)
	if fresh, err := d.store.GetRun(run.ID); err == nil {
		run.Sandbox = fresh.Sandbox
	}
	now := d.now()
	run.Status, run.StatusMsg, run.FinishedAt = model.RunFailed, "provision failed", &now
	run.ErrorMsg = cause.Error()
	if run.Sandbox.Launched {
		run.Status, run.StatusMsg, run.FinishedAt = model.RunParked, "provision failed · "+run.WorkspaceKept(), nil
		run.StopReason = model.StopReasonProcessCrashed
	}
	if !d.saveProvisioning(&run) {
		return d.abandonSandboxStart(ctx, run)
	}
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now, RunID: run.ID, Type: "failed", Status: run.Status, Message: cause.Error(), Source: "daemon",
	})
	if !run.Sandbox.Launched && paneErr == nil {
		d.discardUnusedSandbox(ctx, run)
	}
	if fresh, err := d.store.GetRun(run.ID); err == nil {
		run = fresh
	}
	d.broadcastEvent("run.updated", &run)
	return false
}

func (d *Daemon) abandonSandboxStart(ctx context.Context, run model.Run) bool {
	paneErr := d.closeRunPanes(ctx, &run)
	if fresh, err := d.store.GetRun(run.ID); err == nil {
		run = fresh
	}
	if paneErr == nil && !run.Sandbox.Launched {
		d.discardUnusedSandbox(ctx, run)
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level: "info", Component: "provision", RunID: run.ID, Host: run.AssignedHost, Action: "provision.cancelled",
	})
	if fresh, err := d.store.GetRun(run.ID); err == nil {
		d.broadcastEvent("run.updated", &fresh)
	}
	return false
}

func (d *Daemon) resetUnusedSandbox(ctx context.Context, run model.Run) {
	b, err := d.boxOf(run)
	if err != nil {
		return
	}
	err = b.locked(ctx, func() error {
		if b.run.Sandbox.Launched || !b.run.Sandbox.Running {
			return nil
		}
		b.d.stopSandboxBoardBridge(b.run.ID)
		if err := b.tool.Remove(ctx, b.run.Sandbox.Name); err != nil {
			return err
		}
		return b.update(func(s *model.RunSandbox) { s.Running, s.Home = false, "" })
	})
	if err != nil {
		b.log("sandbox.reset", err, nil)
	}
}

func (d *Daemon) resumeInSandbox(ctx context.Context, run model.Run) (model.Run, error) {
	b, err := d.boxOf(run)
	if err != nil {
		return run, err
	}
	if run.Status.IsActive() {
		clearDisconnectFields(&run)
		run.Status = model.RunParked
		run.StopReason = model.StopReasonBlockVanished
		run.StatusMsg = "Rex terminal closed · " + run.WorkspaceKept()
	}
	if run, err = d.commitRun(run); err != nil {
		return run, err
	}
	err = b.locked(ctx, func() error { return d.startAgentInBox(ctx, b, &run, d.resumeLaunch) })
	if err != nil {
		err = errors.Join(fmt.Errorf("resume run %s: %w", run.ID, err), d.stopSandboxInto(ctx, &run))
		return run, err
	}
	d.pollMu.Lock()
	delete(d.unreachableCount, run.ID)
	d.pollMu.Unlock()
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: d.now(), RunID: run.ID, Type: "resumed", Status: model.RunWorking, Message: "resumed in its sandbox", Source: "daemon",
	})
	b.log("run.resumed", nil, map[string]any{"session_id": run.RexSessionID, "block_id": run.RexBlockID})
	d.broadcastEvent("run.updated", &run)
	return run, nil
}

func (d *Daemon) discardUnusedSandbox(ctx context.Context, run model.Run) {
	if run.Sandbox.Name == "" {
		return
	}
	b, err := d.boxOf(run)
	if err == nil {
		err = b.giveBack(ctx, true)
	}
	if err != nil {
		d.logWorktreeKept(run, d.runHost(run), "remove failed", err)
	}
}
