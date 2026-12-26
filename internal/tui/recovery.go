package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

const offlineCloseKeepReason = "remote host is unreachable"

type daemonStarter interface {
	EnsureRunning(ctx context.Context, cfg *config.Config) error
}

func (m *Model) connectSubCmd() tea.Cmd {
	if m.daemon == nil {
		return nil
	}
	api := m.daemon
	return func() tea.Msg {
		ctx, cancel := context.WithCancel(context.Background())
		ch, err := api.Subscribe(ctx)
		if err != nil {
			cancel()
			return subConnectedMsg{err: err}
		}
		return subConnectedMsg{ch: ch, cancel: cancel}
	}
}

func waitSubEventCmd(ch <-chan ipc.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return subEventMsg{closed: true}
		}
		return subEventMsg{ev: ev}
	}
}

func (m *Model) scheduleReconnectCmd() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg {
		return subReconnectMsg{}
	})
}

func (m *Model) reconnectDaemonCmd() tea.Cmd {
	if m.daemon == nil {
		return nil
	}
	api := m.daemon
	cfg := m.cfg
	return func() tea.Msg {
		if starter, ok := api.(daemonStarter); ok && cfg != nil {
			startCtx, cancelStart := context.WithTimeout(context.Background(), 5*time.Second)
			_ = starter.EnsureRunning(startCtx, cfg)
			cancelStart()
		}
		ctx, cancel := context.WithCancel(context.Background())
		ch, err := api.Subscribe(ctx)
		if err != nil {
			cancel()
			return subConnectedMsg{err: err}
		}
		return subConnectedMsg{ch: ch, cancel: cancel}
	}
}

func renderDaemonOfflineTag(st styles, online bool, hasDaemon bool) string {
	if online || !hasDaemon {
		return ""
	}
	return " " + st.daemonOfflineTag.Render("· daemon offline (reconnecting...)")
}

func renderDaemonStatusTag(st styles, online, tried, hasDaemon bool, width int) string {
	if !hasDaemon {
		return ""
	}
	if !tried {
		label := "· connecting..."
		if width < 40 {
			label = "…"
		}
		return " " + st.syncTag.Render(label)
	}
	if online {
		return ""
	}
	if width < 70 {
		return " " + st.daemonOfflineTag.Render("⊘ offline")
	}
	return " " + st.daemonOfflineTag.Render("· daemon offline (reconnecting...)")
}

func (m *Model) daemonOffline() bool {
	return m.daemon != nil && m.daemonTried && !m.daemonOnline
}

func (m *Model) daemonStatusTag(width int) string {
	return renderDaemonStatusTag(m.styles, m.daemonOnline, m.daemonTried, m.daemon != nil, width)
}

func formatDisconnectedRunMessage(run model.Run, now time.Time) string {
	host := strings.TrimSpace(run.AssignedHost)
	if host == "" {
		host = strings.TrimSpace(run.RexHost)
	}
	if host == "" {
		host = "host"
	}
	host = model.HostDisplayName(host, nil)
	if run.DisconnectedAt != nil {
		dur := formatRunDuration(now.Sub(*run.DisconnectedAt))
		if run.DisconnectEscalated {
			return fmt.Sprintf("disconnected · %s unreachable %s", host, dur)
		}
		return fmt.Sprintf("disconnected · reconnecting to %s (%s)", host, dur)
	}
	if msg := strings.TrimSpace(run.StatusMsg); msg != "" {
		return msg
	}
	return "disconnected · reconnecting to " + host
}

func hasNonZeroExitCode(run model.Run) bool {
	return run.ExitCode != nil && *run.ExitCode != 0
}

func formatInterruptedRunMessage(run model.Run) string {
	switch run.StopReason {
	case model.StopReasonProcessCrashed:
		if run.ExitCode != nil && *run.ExitCode < 0 && strings.TrimSpace(run.ErrorMsg) != "" {
			return strings.TrimSpace(run.ErrorMsg) + " · worktree kept"
		}
		if hasNonZeroExitCode(run) {
			return fmt.Sprintf("crashed (exit %d) · worktree kept", *run.ExitCode)
		}
		if msg := strings.TrimSpace(run.ErrorMsg); msg != "" {
			return msg + " · worktree kept"
		}
		return "crashed · worktree kept"
	case model.StopReasonBlockVanished:
		return "interrupted · Rex terminal closed · worktree kept"
	default:
		if msg := strings.TrimSpace(run.StatusMsg); msg != "" {
			return msg
		}
		return "interrupted · worktree kept"
	}
}

func formatStopReasonLabel(reason string) string {
	switch reason {
	case model.StopReasonProcessCrashed:
		return "PROCESS CRASHED"
	case model.StopReasonBlockVanished:
		return "TERMINAL CLOSED / SERVER RESTARTED"
	case model.StopReasonProcessExited:
		return "PROCESS EXITED"
	case model.StopReasonUserSuspend:
		return "SUSPENDED"
	default:
		return "ERROR"
	}
}

func renderRunDiagnosticSection(m *runDetailView, st styles, innerWidth int, now time.Time) []string {
	run := m.run
	msgBudget := maxInt(10, innerWidth-2)

	if run.Status == model.RunDisconnected && m.extraErr == "" && strings.TrimSpace(run.ErrorMsg) == "" {
		lines := []string{st.detailWarnBoxBar.Render("⊘ HOST DISCONNECTED")}
		addWarn := func(text string) {
			for _, line := range wrapText(text, msgBudget) {
				lines = append(lines, st.detailWarnBoxBar.Render("┃")+" "+st.badgeWarn.Render(line))
			}
		}
		addWarn(formatDisconnectedRunMessage(run, now))
		if run.DisconnectEscalated {
			addWarn("Host remained unreachable past grace timeout; press x to close locally and defer remote cleanup.")
		} else {
			addWarn("Waiting for host to reconnect automatically (no duplicate agent will be launched).")
		}
		return lines
	}

	heading := "▲ ERROR"
	if run.WasInterrupted() {
		heading = "▲ INTERRUPTED · " + formatStopReasonLabel(run.StopReason)
	} else if run.PendingCleanup && m.extraErr == "" && strings.TrimSpace(run.ErrorMsg) == "" {
		heading = "⊘ REMOTE CLEANUP PENDING"
		if !run.PendingWorktreeCleanup {
			heading = "⊘ REMOTE STOP PENDING"
		}
	}

	barStyle := st.detailErrBoxBar
	lineStyle := st.errorLine
	if run.PendingCleanup && !run.WasInterrupted() && m.extraErr == "" && strings.TrimSpace(run.ErrorMsg) == "" {
		barStyle = st.detailWarnBoxBar
		lineStyle = st.badgeWarn
	}

	lines := []string{barStyle.Render(heading)}
	addCallout := func(text string) {
		for _, line := range wrapText(text, msgBudget) {
			lines = append(lines, barStyle.Render("┃")+" "+lineStyle.Render(line))
		}
	}
	if m.extraErr != "" {
		addCallout("Focus failed: " + m.extraErr)
	}
	if errMsg := strings.TrimSpace(run.ErrorMsg); errMsg != "" {
		addCallout(errMsg)
	}
	if hasNonZeroExitCode(run) {
		addCallout(fmt.Sprintf("Exit code: %d", *run.ExitCode))
	}
	if statusMsg := strings.TrimSpace(run.StatusMsg); statusMsg != "" && statusMsg != strings.TrimSpace(run.ErrorMsg) {
		addCallout("Status: " + statusMsg)
	}
	if run.PendingCleanup {
		if run.PendingWorktreeCleanup {
			addCallout("Remote terminal/worktree cleanup will run automatically once the host reconnects.")
		} else {
			addCallout("The remote terminal will be closed automatically once the host reconnects; the worktree is kept.")
		}
	}

	if tail := strings.TrimSpace(run.LastOutputTail); tail != "" {
		lines = append(lines, "")
		lines = append(lines, st.detailLabel.Render("  Last terminal output:"))
		tailBudget := maxInt(10, innerWidth-4)
		tailLines := strings.Split(tail, "\n")
		if len(tailLines) > 8 {
			omitted := len(tailLines) - 8
			tailLines = tailLines[len(tailLines)-8:]
			lines = append(lines, "    "+st.detailMutedVal.Render(fmt.Sprintf("... earlier output omitted (%d lines)", omitted)))
		}
		for _, tl := range tailLines {
			for _, wl := range wrapText(tl, tailBudget) {
				lines = append(lines, "    "+st.detailTailLine.Render(wl))
			}
		}
	}
	return lines
}

func runLastOutputPath(runDir string) string {
	dir := strings.TrimSpace(runDir)
	if dir == "" {
		return ""
	}
	p := filepath.Join(dir, "last_output.txt")
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

func canFocusRun(run model.Run) bool {
	return run.Status.IsActive() && run.Status != model.RunDisconnected && strings.TrimSpace(run.RexSessionID) != ""
}
