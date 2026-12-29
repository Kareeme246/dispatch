package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
)

const (
	shellStopLimit = 2 * time.Minute
	boxShellScript = `export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
if [ -f "$HOME/dispatch/run/tart-env.sh" ]; then
  . "$HOME/dispatch/run/tart-env.sh"
fi
cd "$HOME/dispatch/repo" 2>/dev/null || cd "$HOME"
if command -v bash >/dev/null 2>&1; then exec bash -l; fi
exec sh -l`
)

func (d *Daemon) handleShell(ctx context.Context, conn net.Conn, rest io.Reader, req ipc.Request) {
	var params ipc.RunIDParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		writeResponse(conn, errResponse(fmt.Errorf("invalid %s params: %w", req.Method, err)))
		return
	}
	argv, end, err := d.openShell(ctx, strings.TrimSpace(params.ID))
	if err != nil {
		writeResponse(conn, errResponse(err))
		return
	}
	writeResponse(conn, okResponse(ipc.ShellSession{Argv: argv}))
	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, rest)
		close(closed)
	}()
	select {
	case <-closed:
	case <-ctx.Done():
	}
	if err := end(); err != nil {
		writeResponse(conn, errResponse(err))
	}
}

func (d *Daemon) openShell(ctx context.Context, runID string) (argv []string, end func() error, err error) {
	release, err := d.beginOwnedOp(ctx, runID, "open in a shell")
	if err != nil {
		return nil, nil, err
	}
	run, err := d.store.GetRun(runID)
	if err == nil {
		err = shellProblem(run)
	}
	var b *box
	if err == nil {
		b, err = d.boxOf(run)
	}
	if err != nil {
		release()
		return nil, nil, err
	}
	d.sandboxes.setShell(runID, true)
	end = func() error {
		defer release()
		defer d.sandboxes.setShell(runID, false)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shellStopLimit)
		defer cancel()
		return d.stopSandboxInto(ctx, &run)
	}
	err = b.locked(ctx, func() error { return b.restart(ctx, true) })
	if errors.Is(err, sandbox.ErrGone) {
		_ = b.update(func(s *model.RunSandbox) { s.Running = false })
		err = fmt.Errorf("the sandbox of run %s no longer exists", runID)
	}
	if err == nil {
		argv, err = b.tool.TerminalCommand(b.run.Sandbox.Name, "sh", "-c", boxShellScript)
	}
	if err != nil {
		return nil, nil, errors.Join(err, end())
	}
	b.log("sandbox.shell", nil, nil)
	d.broadcastEvent("run.updated", &b.run)
	return argv, end, nil
}

func shellProblem(run model.Run) error {
	switch {
	case !run.Sandboxed():
		return fmt.Errorf("run %s has no sandbox; its worktree is %q", run.ID, run.WorktreePath)
	case run.Status.IsActive() || run.Status == model.RunQueued:
		return fmt.Errorf("run %s is %s; use `dispatch run suspend %s` before you open its sandbox", run.ID, run.Status, run.ID)
	case run.Sandbox.Discard:
		return fmt.Errorf("run %s cannot be opened: %w", run.ID, errDiscarded)
	case !run.HasWorkspace() || !run.Sandbox.Launched:
		return fmt.Errorf("run %s has no sandbox any more", run.ID)
	default:
		return nil
	}
}
