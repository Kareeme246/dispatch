package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

type fakeStarterDaemon struct {
	*fakeDaemon
	ensureCalls int
}

func (f *fakeStarterDaemon) EnsureRunning(_ context.Context, _ *config.Config) error {
	f.ensureCalls++
	return nil
}

func TestDisconnectedAndCrashedVisualIndicators(t *testing.T) {
	st := defaultStyles()
	now := time.Now().UTC().Add(-4 * time.Minute)
	disc := model.Run{
		ID:             "run-disc",
		Project:        "dispatch",
		Source:         "linear",
		IssueID:        "OFF-24",
		AssignedHost:   "pro16",
		Status:         model.RunDisconnected,
		DisconnectedAt: &now,
	}
	badge := renderRunStatusBadge(disc, "⠋", st)
	if !strings.Contains(badge, "⊘") || strings.Contains(badge, "⠋") {
		t.Fatalf("expected disconnected badge to render ⊘ without spinner, got %q", badge)
	}
	if msg := runMessage(disc); !strings.Contains(msg, "pro16") || !strings.Contains(msg, "4m") {
		t.Fatalf("expected disconnected message with host and elapsed duration, got %q", msg)
	}

	code := -1
	crashed := model.Run{
		ID:             "run-crash",
		Project:        "dispatch",
		Source:         "linear",
		IssueID:        "OFF-24",
		Status:         model.RunParked,
		StopReason:     model.StopReasonProcessCrashed,
		ExitCode:       &code,
		ErrorMsg:       "agent exited (signal: killed)",
		LastOutputTail: "fatal error: out of memory\nsignal: killed",
		WorktreePath:   "/tmp/wt",
	}
	crashBadge := renderRunStatusBadge(crashed, "⠋", st)
	if !strings.Contains(crashBadge, "⚠") {
		t.Fatalf("expected crashed parked run to show ⚠, got %q", crashBadge)
	}

	suspended := model.Run{
		ID:           "run-susp",
		Status:       model.RunParked,
		StopReason:   model.StopReasonUserSuspend,
		StatusMsg:    "suspended · worktree kept",
		WorktreePath: "/tmp/wt",
	}
	suspBadge := renderRunStatusBadge(suspended, "⠋", st)
	if !strings.Contains(suspBadge, "‖") {
		t.Fatalf("expected manually suspended run to show ‖, got %q", suspBadge)
	}

	for name, tc := range map[string]struct {
		run  model.Run
		want agentGroup
	}{
		"reconnecting": {model.Run{Status: model.RunDisconnected}, groupWorking},
		"unreachable":  {model.Run{Status: model.RunDisconnected, DisconnectEscalated: true}, groupNeedsYou},
		"crashed":      {model.Run{Status: model.RunParked, StopReason: model.StopReasonProcessCrashed}, groupNeedsYou},
		"suspended":    {suspended, groupParked},
	} {
		if got, ok := agentGroupOf(tc.run, now); !ok || got != tc.want {
			t.Errorf("%s run is in group %d, want %d", name, got, tc.want)
		}
	}
}

func TestRunDetailRendersCrashTailAndOfflineCloseModal(t *testing.T) {
	st := defaultStyles()
	km := defaultKeyMap()
	code := 137
	crashed := model.Run{
		ID:               "run-crash-detail",
		Project:          "dispatch",
		Source:           "linear",
		IssueID:          "OFF-24",
		IssueTitle:       "Crash recovery",
		HarnessSessionID: "11111111-2222-4333-8444-555555555555",
		Status:           model.RunParked,
		StopReason:       model.StopReasonProcessCrashed,
		ExitCode:         &code,
		ErrorMsg:         "agent exited with code 137",
		LastOutputTail:   "panic: runtime error",
		WorktreePath:     "/tmp/wt",
	}
	v := newRunDetailView(crashed, nil, "")
	v.showDebug = true
	rendered := strings.Join(v.render(st, km, 90, 40, "⠋"), "\n")
	if !strings.Contains(rendered, "PROCESS CRASHED") || !strings.Contains(rendered, "panic: runtime error") || !strings.Contains(rendered, "Exit code: 137") || !strings.Contains(rendered, "11111111-2222-4333-8444-555555555555") {
		t.Fatalf("expected crash diagnostics, output tail, and session ID in run detail:\n%s", rendered)
	}

	disc := model.Run{
		ID:           "run-offline-modal",
		Project:      "dispatch",
		Source:       "linear",
		IssueID:      "OFF-24",
		AssignedHost: "pro16",
		Status:       model.RunDisconnected,
		WorktreePath: "/tmp/wt",
	}
	if runCanSuspend(disc) || canFocusRun(disc) {
		t.Fatalf("disconnected run must not be focusable or suspendable")
	}
	modal := newCloseConfirmModal(disc, offlineCloseKeepReason)
	modalView := modal.view(st, 90, 40)
	if !strings.Contains(modalView, "remote host is unreachable") || !strings.Contains(modalView, "defer cleanup") {
		t.Fatalf("expected offline close confirmation modal copy:\n%s", modalView)
	}
}

func TestTUIReconnectAutoRestartsDaemonWhenSupported(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	fd := &fakeStarterDaemon{
		fakeDaemon: &fakeDaemon{
			subCh: make(chan ipc.Event),
		},
	}
	m := newModelWithDeps(cfg, nil, nil, fd, nil)
	m.daemonOnline = false

	tag := renderDaemonOfflineTag(m.styles, m.daemonOnline, m.daemon != nil)
	if !strings.Contains(tag, "daemon offline") {
		t.Fatalf("expected daemon offline tag when disconnected, got %q", tag)
	}

	cmd := m.reconnectDaemonCmd()
	if cmd == nil {
		t.Fatalf("expected reconnect command")
	}
	msg := cmd()
	if fd.ensureCalls != 1 {
		t.Fatalf("expected EnsureRunning called once on reconnect, got %d", fd.ensureCalls)
	}
	if _, ok := msg.(subConnectedMsg); !ok {
		t.Fatalf("expected subConnectedMsg, got %T", msg)
	}
}

func TestOfflineCloseModalWrapsTextAndUsesConsistentWording(t *testing.T) {
	disc := model.Run{
		ID:           "run-offline-wrap",
		Project:      "dispatch",
		Source:       "linear",
		IssueID:      "OFF-24",
		AssignedHost: "pro16",
		Status:       model.RunDisconnected,
		WorktreePath: "/tmp/wt/off-24",
	}

	for _, sz := range []struct{ w, h int }{{160, 45}, {80, 24}} {
		m, _, _, _ := newTestHarnessModel(t)
		m.width = sz.w
		m.height = sz.h
		m.closeConfirm = newCloseConfirmModal(disc, offlineCloseKeepReason)

		rendered := m.closeConfirm.view(m.styles, m.width, m.height)
		lines := strings.Split(rendered, "\n")
		if len(lines) > sz.h {
			t.Fatalf("%dx%d: modal height %d exceeds viewport %d:\n%s", sz.w, sz.h, len(lines), sz.h, xansi.Strip(rendered))
		}
		for i, line := range lines {
			if lw := lipgloss.Width(line); lw > sz.w {
				t.Fatalf("%dx%d: modal line %d width %d exceeds %d: %q", sz.w, sz.h, i, lw, sz.w, xansi.Strip(line))
			}
		}

		plain := xansi.Strip(rendered)
		collapsed := strings.Join(strings.Fields(strings.ReplaceAll(plain, "│", " ")), " ")
		for _, want := range []string{
			"Cannot verify worktree or close remote terminal while host is offline.",
			"Closing cancels locally now and cleans up remotely once the host reconnects.",
			"Close locally & defer cleanup",
			"enter/x close locally & defer cleanup",
			"enter close locally & defer cleanup",
		} {
			if !strings.Contains(collapsed, want) {
				t.Fatalf("%dx%d: expected %q in offline close modal:\n%s", sz.w, sz.h, want, plain)
			}
		}
		if strings.Contains(strings.ToLower(plain), "close & discard") {
			t.Fatalf("%dx%d: offline close modal must not say close & discard:\n%s", sz.w, sz.h, plain)
		}
		if strings.Contains(plain, "of…") || strings.Contains(plain, "host…") || strings.Contains(plain, "of...") || strings.Contains(plain, "host...") {
			t.Fatalf("%dx%d: offline close modal truncated warning/consequence text:\n%s", sz.w, sz.h, plain)
		}
	}
}
