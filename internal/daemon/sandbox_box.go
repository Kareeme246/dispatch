package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

const (
	boxCommandLimit = 30 * time.Second
)

var (
	allRuns        = store.RunFilter{}
	boxHome        = regexp.MustCompile(`^(/[A-Za-z0-9._-]+){1,8}$`)
	conversationID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	errDiscarded   = errors.New("its sandbox is being removed")
)

type box struct {
	d    *Daemon
	run  model.Run
	tool sandbox.Provider
}

func (d *Daemon) boxOf(run model.Run) (*box, error) {
	tool, err := d.runSandboxTool(run)
	if err != nil {
		return nil, err
	}
	return &box{d: d, run: run, tool: tool}, nil
}

func (b *box) update(change func(*model.RunSandbox)) error {
	saved, err := b.d.updateSandbox(b.run.ID, change)
	if err == nil {
		b.run.Sandbox = saved.Sandbox
	}
	return err
}

func (d *Daemon) updateSandbox(runID string, change func(*model.RunSandbox)) (model.Run, error) {
	d.pollMu.Lock()
	defer d.pollMu.Unlock()
	return d.store.UpdateSandbox(runID, change)
}

func (b *box) locked(ctx context.Context, do func() error) error {
	release, err := b.d.sandboxes.lock(ctx, b.run.ID)
	if err != nil {
		return err
	}
	defer release()
	fresh, err := b.d.store.GetRun(b.run.ID)
	if err != nil {
		return err
	}
	b.run = fresh
	return do()
}

func (b *box) restart(ctx context.Context, mustExist bool) error {
	if b.run.Sandbox.Discard {
		return fmt.Errorf("run %s cannot be started: %w", b.run.ID, errDiscarded)
	}
	agent, err := b.d.harnesses.SandboxAgent(b.run.Harness)
	if err != nil {
		return err
	}
	if err := sandbox.NoteUsed(b.d.cfg.BaseDir, b.run.Sandbox.Provider); err != nil {
		return fmt.Errorf("record the sandbox: %w", err)
	}
	b.d.stopSandboxBoardBridge(b.run.ID)
	if err := b.update(func(s *model.RunSandbox) { s.Running, s.LastCheck = true, nil }); err != nil {
		return fmt.Errorf("record the sandbox: %w", err)
	}
	return b.tool.Restart(ctx, sandbox.Spec{Name: b.run.Sandbox.Name, RunID: b.run.ID, Agent: agent, MustExist: mustExist})
}

func (b *box) repo() string { return path.Join(b.run.Sandbox.Home, "dispatch/repo") }

func (b *box) artifacts() string { return path.Join(b.run.Sandbox.Home, "dispatch/run/artifacts") }

func (b *box) Run(ctx context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, boxCommandLimit)
	defer cancel()
	out, _, err := b.tool.Exec(ctx, b.run.Sandbox.Name, nil, append([]string{name}, args...)...)
	return out, nil, err
}

func (b *box) LookPath(string) (string, error) {
	return "", errors.New("programs cannot be looked up in a sandbox")
}

func probeSandboxHome(ctx context.Context, tool sandbox.Provider, name string) (string, error) {
	if tool == nil || name == "" {
		return "", errors.New("sandbox is not available")
	}
	probeCtx, cancel := context.WithTimeout(ctx, boxCommandLimit)
	defer cancel()
	out, _, err := tool.Exec(probeCtx, name, nil, "sh", "-c", `printf '%s\n' "$HOME"`)
	if err != nil {
		return "", err
	}
	home := strings.TrimSpace(string(out))
	if !boxHome.MatchString(home) {
		return "", fmt.Errorf("the sandbox reported an unusable home directory %.80q", home)
	}
	return home, nil
}

func (b *box) ensureHome(ctx context.Context) error {
	if b.run.Sandbox.Home != "" {
		return nil
	}
	home, err := probeSandboxHome(ctx, b.tool, b.run.Sandbox.Name)
	if err != nil {
		return err
	}
	return b.update(func(s *model.RunSandbox) { s.Home = home })
}

func (b *box) check(ctx context.Context, deliveredHead string) (worktree.Status, error) {
	if b.run.Sandbox.Home == "" {
		if !b.run.Sandbox.Launched {
			return worktree.Status{}, nil
		}
		if err := b.ensureHome(ctx); err != nil {
			return worktree.Status{}, err
		}
	}
	return worktree.NewManager(b).Inspect(ctx, b.repo(), deliveredHead)
}

func (b *box) inspect(ctx context.Context, deliveredHead string) (status worktree.Status, err error) {
	err = b.locked(ctx, func() error {
		if b.run.Sandbox.Discard || b.run.Sandbox.Name == "" || !b.run.Sandbox.Launched {
			return nil
		}
		if b.run.Sandbox.Running {
			if status, err = b.check(ctx, deliveredHead); err == nil || b.run.Status.IsActive() {
				return err
			}
		}
		err := b.restart(ctx, true)
		if errors.Is(err, sandbox.ErrGone) {
			status = worktree.Status{}
			return b.update(func(s *model.RunSandbox) { s.Running = false })
		}
		if err != nil {
			return err
		}
		status, err = b.check(ctx, deliveredHead)
		return errors.Join(err, b.stop(ctx))
	})
	return status, err
}

func (b *box) lastKnown(context.Context) (worktree.Status, error) {
	last := b.run.Sandbox.LastCheck
	if last == nil {
		if !b.run.Sandbox.Launched || b.run.Sandbox.Discard {
			return worktree.Status{}, nil
		}
		return worktree.Status{}, errors.New("it was not inspected since it last ran")
	}
	return worktree.Status{Exists: true, Head: last.Head, Dirty: last.Dirty, Unpushed: last.Unpushed}, nil
}

func (b *box) giveBack(ctx context.Context, force bool) error {
	if !force {
		status, err := b.inspect(ctx, "")
		if err != nil {
			return fmt.Errorf("could not inspect sandbox: %w", err)
		}
		if !status.SafeToReturn() {
			return fmt.Errorf("%s; look at it with `dispatch run shell %s`, or close the run with --force", worktree.DescribeKeepReason("sandbox", status.KeepReason()), b.run.ID)
		}
	}
	return b.locked(ctx, func() error {
		if b.run.Sandbox.Name == "" {
			return nil
		}
		if b.d.sandboxes.shellOpen(b.run.ID) {
			return fmt.Errorf("a shell is open in the sandbox of run %s", b.run.ID)
		}
		if err := b.update(func(s *model.RunSandbox) { s.Discard = true }); err != nil {
			return err
		}
		return b.remove(ctx)
	})
}

func (b *box) remove(ctx context.Context) error {
	b.d.stopSandboxBoardBridge(b.run.ID)
	if b.run.Sandbox.Running && b.run.Sandbox.Launched {
		_ = b.copyBack(ctx)
	}
	if err := b.tool.Remove(ctx, b.run.Sandbox.Name); err != nil {
		return err
	}
	b.d.sandboxes.forgetCopy(b.run.ID)
	return b.update(func(s *model.RunSandbox) { *s = model.RunSandbox{Provider: s.Provider} })
}

func (b *box) reassignedTo() (string, error) { return "", nil }

func (b *box) stop(ctx context.Context) error {
	if !b.run.Sandbox.Running {
		return nil
	}
	var last *model.SandboxCheck
	if b.run.Sandbox.Launched {
		_ = b.copyBack(ctx)
		if status, err := b.check(ctx, ""); err == nil && status.Exists {
			last = &model.SandboxCheck{Head: status.Head, Dirty: status.Dirty, Unpushed: status.Unpushed}
		}
	}
	b.d.stopSandboxBoardBridge(b.run.ID)
	b.voidLaunch(ctx)
	if err := b.tool.Stop(ctx, b.run.Sandbox.Name); err != nil {
		b.log("sandbox.stop", err, nil)
		return err
	}
	b.log("sandbox.stop", nil, nil)
	return b.update(func(s *model.RunSandbox) { s.Running, s.BoardURL, s.LastCheck = false, "", last })
}

func (b *box) voidLaunch(ctx context.Context) {
	if b.run.Sandbox.Home == "" && b.run.Sandbox.Launched && b.run.Sandbox.Running {
		_ = b.ensureHome(ctx)
	}
	if b.run.Sandbox.Home != "" {
		_, _, _ = b.Run(ctx, "", "rm", "-f", b.runFile("launch.sh"), b.runFile("tart-env.sh"))
	}
}

func (b *box) copyBack(ctx context.Context) error {
	if b.run.Sandbox.Home == "" && b.run.Sandbox.Launched && b.run.Sandbox.Running {
		_ = b.ensureHome(ctx)
	}
	if b.run.Sandbox.Home == "" || b.run.ArtifactDir == "" {
		return nil
	}
	refused, err := b.tool.CopyOut(ctx, b.run.Sandbox.Name, b.artifacts(), filepath.Clean(b.run.ArtifactDir), sandbox.ArtifactLimits)
	if err != nil || len(refused) > 0 {
		b.log("sandbox.copy", err, map[string]any{"refused": refused})
	}
	if err == nil {
		_, _ = b.d.store.SyncRunArtifacts(b.run)
	}
	b.saveBlocked(ctx)
	b.bindConversation(ctx)
	return err
}

func (b *box) saveBlocked(ctx context.Context) {
	hosts, err := b.tool.Blocked(ctx, b.run.Sandbox.Name)
	if err != nil || len(hosts) == 0 {
		return
	}
	file := filepath.Join(b.run.RunDir, ipc.SandboxBlocked)
	if err := os.WriteFile(file, []byte(strings.Join(hosts, "\n")+"\n"), 0o644); err != nil {
		b.log("sandbox.blocked", err, nil)
	}
}

func (b *box) bindConversation(ctx context.Context) {
	if b.run.HarnessSessionID != "" || !b.d.harnesses.NeedsSessionDiscovery(b.run.Harness) {
		return
	}
	var script string
	switch b.d.harnesses.AdapterFor(b.run.Harness) {
	case "codex":
		script = `cd "$HOME/.codex/sessions" && find . -name 'rollout-*.jsonl' | sed 's|.*/||' | sort | head -n 1 | sed 's/^rollout-[0-9]*-[0-9]*-[0-9]*T[0-9]*-[0-9]*-[0-9]*-//; s/[.]jsonl$//'`
	case "agy":
		script = `grep -Eo '(Created|Streaming) conversation [0-9a-fA-F-]{36}' "$HOME/dispatch/run/agy.log" | head -n 1 | sed 's/.* //'`
	default:
		return
	}
	out, _, err := b.Run(ctx, "", "sh", "-c", script)
	id := strings.TrimSpace(string(out))
	if err != nil || !conversationID.MatchString(id) {
		return
	}
	b.d.pollMu.Lock()
	defer b.d.pollMu.Unlock()
	fresh, err := b.d.store.GetRun(b.run.ID)
	if err != nil || fresh.HarnessSessionID != "" {
		return
	}
	fresh.HarnessSessionID = id
	if saved, err := b.d.store.UpdateRun(fresh); err == nil {
		b.run = saved
		b.d.logDiscoveredSessionID(saved, b.d.now())
	}
}

func (b *box) log(action string, err error, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	details["sandbox"] = b.run.Sandbox.Name
	entry := debuglog.Entry{
		Level: "info", Component: "sandbox", RunID: b.run.ID, Host: b.run.AssignedHost, Action: action, Details: details,
	}
	if err != nil {
		entry.Level, entry.Error = "warn", err.Error()
	}
	b.d.logger.LogRun(b.run.RunDir, entry)
}

func (d *Daemon) stopSandbox(ctx context.Context, run model.Run) error {
	if !run.Sandboxed() || !run.HasWorkspace() {
		return nil
	}
	b, err := d.boxOf(run)
	if err == nil {
		err = b.locked(ctx, func() error { return b.stop(ctx) })
	}
	if err != nil {
		return fmt.Errorf("the sandbox of run %s is still running, and dispatch keeps trying to stop it: %w", run.ID, err)
	}
	return nil
}

func (d *Daemon) leaveSandbox(ctx context.Context, run *model.Run) error {
	if run.Sandboxed() && !run.Sandbox.Launched {
		d.discardUnusedSandbox(ctx, *run)
	}
	return d.stopSandboxInto(ctx, run)
}

func (d *Daemon) stopSandboxInto(ctx context.Context, run *model.Run) error {
	if !run.Sandboxed() {
		return nil
	}
	err := d.stopSandbox(ctx, *run)
	if fresh, gerr := d.store.GetRun(run.ID); gerr == nil {
		*run = fresh
	}
	d.broadcastEvent("run.updated", run)
	return err
}
