package tui

import (
	"context"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

type deadlineDaemon struct {
	*fakeDaemon
	short map[string]time.Duration
	calls int
}

func (d *deadlineDaemon) note(ctx context.Context, action string) {
	d.calls++
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 119*time.Second {
		d.short[action] = time.Until(deadline)
	}
}

func (d *deadlineDaemon) ResumeRun(ctx context.Context, id string) (model.Run, error) {
	d.note(ctx, "resume")
	return d.fakeDaemon.ResumeRun(ctx, id)
}

func (d *deadlineDaemon) SuspendRun(ctx context.Context, id string) (model.Run, error) {
	d.note(ctx, "suspend")
	return d.fakeDaemon.SuspendRun(ctx, id)
}

func (d *deadlineDaemon) CloseRun(ctx context.Context, id string, force bool) (ipc.CloseRunResult, error) {
	d.note(ctx, "close")
	return d.fakeDaemon.CloseRun(ctx, id, force)
}

func TestRunActionsAllowSlowRemoteHosts(t *testing.T) {
	m, fake, _, _ := newTestHarnessModel(t)
	d := &deadlineDaemon{fakeDaemon: fake, short: map[string]time.Duration{}}
	m.daemon = d
	m.activePane, m.mainTab, m.agentCursor = paneMain, tabAgents, 0
	run := m.visibleRuns()[0]

	pumpCmd(m, m.suspendSelectedRun())
	pumpCmd(m, m.resumeSelectedRun())
	pumpCmd(m, m.closeRun(run, true))
	if d.calls != 3 || len(d.short) != 0 {
		t.Fatalf("calls=%d, actions cut off before a remote host can answer: %v", d.calls, d.short)
	}
}
