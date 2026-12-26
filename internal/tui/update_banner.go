package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/tools"
)

type updateCheckDoneMsg struct {
	source string
	notice *tools.UpdateNotice
	forced bool
	seq    int
}

func (m *Model) checkUpdateOnInitCmd() tea.Cmd {
	if m.toolMgr == nil || m.cfg == nil || !m.cfg.Updates.CheckEnabled() || tools.IsDevVersion(m.version) {
		return nil
	}
	return checkUpdateCmd("init", m.toolMgr, m.cfg.UpdateCheckPath(), m.version, false)
}

func checkUpdateCmd(source string, mgr *tools.Manager, cachePath, version string, force bool) tea.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	return checkUpdateCmdWithContext(ctx, source, 0, mgr, cachePath, version, force, cancel)
}

func checkUpdateCmdWithContext(ctx context.Context, source string, seq int, mgr *tools.Manager, cachePath, version string, force bool, cancel context.CancelFunc) tea.Cmd {
	return func() tea.Msg {
		if cancel != nil {
			defer cancel()
		}
		if mgr == nil {
			return updateCheckDoneMsg{source: source, forced: force, seq: seq}
		}
		notice := mgr.CheckUpdateCached(ctx, cachePath, version, tools.DefaultUpdateCheckTTL, force)
		return updateCheckDoneMsg{source: source, notice: notice, forced: force, seq: seq}
	}
}

func selfUpdateWithVersionCmd(ctx context.Context, source string, seq int, mgr *tools.Manager, version, cachePath string) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "self-update", err: fmt.Errorf("tool manager unavailable"), seq: seq}
		}
		res, err := mgr.SelfUpdateWithOptions(ctx, tools.SelfUpdateOptions{
			CurrentVersion: version,
			CachePath:      cachePath,
		})
		return toolActionDoneMsg{source: source, action: "self-update", selfUpdate: &res, err: err, seq: seq}
	}
}

func (m *Model) noteSelfUpdate(res *tools.SelfUpdateResult) {
	if res == nil || !res.Updated {
		return
	}
	m.installedUpdate = res.LatestVersion
	m.updateNotice = nil
	if m.settingsModal != nil {
		m.settingsModal.updateNotice = nil
	}
}

func (m *Model) handleUpdateCheckDone(msg updateCheckDoneMsg) (tea.Model, tea.Cmd) {
	if msg.source == "settings" && m.settingsModal != nil && msg.seq != 0 && !m.settingsModal.req.finish(msg.seq) {
		return m, nil
	}
	notice := msg.notice
	installed := notice != nil && m.installedUpdate != "" && !tools.IsNewerVersion(m.installedUpdate, notice.LatestVersion)
	if notice != nil && !installed {
		if !tools.IsDevVersion(m.version) {
			m.updateNotice = notice
		}
		if m.settingsModal != nil {
			m.settingsModal.updateNotice = notice
		}
	}
	if m.settingsModal == nil || msg.source != "settings" {
		return m, nil
	}
	s := m.settingsModal
	s.busy = false
	s.busyText = ""
	s.errText = ""
	switch {
	case notice == nil:
		s.errText = "Could not check latest dispatch release"
	case installed:
		s.statusMsg = fmt.Sprintf("dispatch %s is installed - restart to use it", m.installedUpdate)
	case notice.UpdateAvail && notice.CanSelfUpdate:
		s.statusMsg = fmt.Sprintf("Update available: %s - press u to update", notice.LatestVersion)
	case notice.UpdateAvail:
		s.statusMsg = fmt.Sprintf("Update available: %s - use the command above", notice.LatestVersion)
	case !tools.IsComparableVersion(notice.CurrentVersion):
		s.statusMsg = fmt.Sprintf("Latest release is %s - this build has no release version", notice.LatestVersion)
	default:
		s.statusMsg = fmt.Sprintf("dispatch is up to date (latest release %s)", notice.LatestVersion)
	}
	return m, nil
}

func (m *Model) renderFooter(width int) string {
	avail := maxInt(16, width-2)
	bar := renderFooterBar(m.styles, avail, m.footerHints(), m.toastText, m.toastErr, m.toastCLI, m.keys.hint(ctxMain, actMessages, "details"))
	if m.toastText == "" && m.updateNotice != nil && m.updateNotice.UpdateAvail {
		bar = joinFooterPill(m.styles, avail, m.footerHints(), m.styles.selectionPill, m.updatePillLabel(), "", false)
	}
	return lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(" " + bar)
}

func (m *Model) updatePillLabel() string {
	ctx := ctxMain
	if m.hasFocusView() {
		ctx = ctxDetail
	}
	label := "↑ " + m.updateNotice.LatestVersion
	if hint := m.keys.hint(ctx, actSettings, "settings"); hint != "" {
		label += " (" + hint + ")"
	}
	return label
}

func (m *harnessSettingsModal) dispatchCachePath() string {
	if m.cfg != nil {
		return m.cfg.UpdateCheckPath()
	}
	return ""
}

func (m *harnessSettingsModal) dispatchVersion() string {
	if strings.TrimSpace(m.version) != "" {
		return strings.TrimSpace(m.version)
	}
	return "dev"
}

func (m *harnessSettingsModal) dispatchInstallInfo() tools.InstallInfo {
	if m.installInfo.Method != "" {
		return m.installInfo
	}
	if m.toolMgr == nil {
		return tools.InstallInfo{Method: tools.InstallMethodUnknown}
	}
	return m.toolMgr.DetectInstall(m.dispatchVersion())
}

func (m *harnessSettingsModal) dispatchUpdateAvailable() bool {
	return m.updateNotice != nil && m.updateNotice.UpdateAvail
}

func (m *harnessSettingsModal) handleDispatchUpdateKey(key string) (tea.Cmd, bool) {
	if key == "c" {
		m.toolCursor = 0
		m.busy = true
		m.busyText = "Checking for dispatch updates..."
		m.statusMsg = ""
		ctx, seq := m.req.begin(requestTimeoutQuick)
		return checkUpdateCmdWithContext(ctx, "settings", seq, m.toolMgr, m.dispatchCachePath(), m.dispatchVersion(), true, nil), true
	}
	if m.toolCursor != 0 || (key != "enter" && key != "u") {
		return nil, false
	}
	if key == "enter" {
		info := m.dispatchInstallInfo()
		if !info.CanSelfUpdate {
			command := strings.TrimSpace(info.UpdateCommand)
			if command == "" {
				m.statusMsg = "No update command is available for this install"
				return nil, true
			}
			m.statusMsg = "Copied update command"
			return m.copyCommand(command), true
		}
	}
	return m.triggerDispatchUpdate(), true
}

func (m *harnessSettingsModal) triggerDispatchUpdate() tea.Cmd {
	info := m.dispatchInstallInfo()
	if !info.CanSelfUpdate {
		m.statusMsg = "dispatch does not update this install itself - use the command above"
		return nil
	}
	ctx, seq := m.req.begin(requestTimeoutTool)
	m.busy = true
	m.busyText = "Updating dispatch..."
	m.statusMsg = ""
	return selfUpdateWithVersionCmd(ctx, "settings", seq, m.toolMgr, m.dispatchVersion(), m.dispatchCachePath())
}

func formatSelfUpdateResult(res *tools.SelfUpdateResult, err error) (string, string) {
	if err != nil {
		return "", fmt.Sprintf("dispatch update failed: %v", err)
	}
	if res.Updated {
		if res.LatestVersion != "" {
			return fmt.Sprintf("Updated dispatch to %s (%s) - restart TUI/daemon", res.LatestVersion, res.Method), ""
		}
		return fmt.Sprintf("Updated dispatch (%s) - restart TUI/daemon", res.Method), ""
	}
	if !res.CanSelfUpdate && res.UpdateCommand != "" {
		return fmt.Sprintf("Run: %s", res.UpdateCommand), ""
	}
	if res.Output != "" {
		return res.Output, ""
	}
	return "dispatch is up to date", ""
}

func renderDispatchToolRow(st styles, innerWidth int, selected bool, version string, info tools.InstallInfo, notice *tools.UpdateNotice) string {
	tag := "(self)"
	if info.Method != "" && info.Method != tools.InstallMethodUnknown {
		tag = "(" + string(info.Method) + ")"
	}
	state := checkEnabledState
	tagStyle := st.overlayAuto
	if notice != nil && notice.UpdateAvail {
		state = checkWarnState
		tagStyle = st.overlayWarn
	}
	descText := truncateText("· "+dispatchVersionSummary(version, notice), maxInt(8, innerWidth-len(tag)-20))
	return renderOverlayCheckRow(
		st,
		innerWidth,
		state,
		"dispatch",
		12,
		tag+" "+descText,
		padMetaGap(st, tagStyle.Render(tag), st.overlayMuted.Render(descText)),
		selected,
	)
}

func dispatchVersionSummary(version string, notice *tools.UpdateNotice) string {
	version = displayVersion(version)
	switch {
	case notice == nil:
		return version
	case notice.UpdateAvail:
		return fmt.Sprintf("%s → %s available", version, notice.LatestVersion)
	case tools.IsComparableVersion(version):
		return version + " (up to date)"
	default:
		return fmt.Sprintf("%s (latest release %s)", version, notice.LatestVersion)
	}
}

func renderDispatchUpdateDetail(st styles, innerWidth int, info tools.InstallInfo) []string {
	heading := st.overlaySection.Render(" dispatch update")
	if info.Reason != "" {
		heading += st.overlayMuted.Render(truncateText(" · "+info.Reason, maxInt(10, innerWidth-lipgloss.Width(heading))))
	}
	lines := []string{"", heading}
	return append(lines, renderWrappedCommand(st, innerWidth, "run: "+info.UpdateCommand)...)
}

func renderWrappedCommand(st styles, innerWidth int, command string) []string {
	width := maxInt(10, innerWidth-2)
	parts := []string{command}
	if lipgloss.Width(command) > width {
		parts = strings.Split(strings.ReplaceAll(command, " | ", "\n| "), "\n")
	}
	var lines []string
	for _, part := range parts {
		for _, line := range wrapText(part, width) {
			lines = append(lines, st.overlayAuto.Render(" "+line))
		}
	}
	return lines
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
