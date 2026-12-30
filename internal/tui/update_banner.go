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

const updatePillHintRoom = 26

type updateCheckDoneMsg struct {
	source string
	notice *tools.UpdateNotice
	forced bool
	seq    int
}

func (m *Model) updateAvailable() bool {
	return m.updateNotice != nil && m.updateNotice.UpdateAvail
}

func (m *Model) triggerQuickDispatchUpdate() tea.Cmd {
	if m.updatingDispatch {
		m.setToast("Dispatch update already in progress...", false)
		return nil
	}
	if !m.updateAvailable() {
		if m.toolMgr == nil {
			m.setToast("Tool manager unavailable", true)
			return nil
		}
		m.setToast("Checking for dispatch updates...", false)
		return checkUpdateCmd("main", m.toolMgr, m.cfg.UpdateCheckPath(), m.version, true)
	}
	if !m.updateNotice.CanSelfUpdate {
		cmd := m.openSettings()
		if m.settingsModal != nil {
			m.settingsModal.tab = settingsTabTools
			m.settingsModal.toolCursor = 0
		}
		return cmd
	}
	if m.toolMgr == nil {
		m.setToast("Tool manager unavailable", true)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeoutTool)
	m.updatingDispatch = true
	m.setToast("Updating dispatch...", false)
	return func() tea.Msg {
		defer cancel()
		return selfUpdateWithVersionCmd(ctx, "main", 0, m.toolMgr, m.version, m.cfg.UpdateCheckPath())()
	}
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
		if msg.source == "main" {
			switch {
			case notice == nil:
				m.setToast("Could not check latest dispatch release", true)
			case installed:
				m.setToast(fmt.Sprintf("dispatch %s is installed - restart to use it", m.installedUpdate), false)
			case notice.UpdateAvail && notice.CanSelfUpdate && !tools.IsDevVersion(m.version):
				if k := keyText(m.keys.first(ctxMain, actUpdateDispatch)); k != "" {
					m.setToast(fmt.Sprintf("Update available: %s — press %s to update", notice.LatestVersion, k), false)
				} else {
					m.setToast(fmt.Sprintf("Update available: %s", notice.LatestVersion), false)
				}
			case notice.UpdateAvail:
				if k := keyText(m.keys.first(ctxMain, actSettings)); k != "" {
					m.setToast(fmt.Sprintf("Update available: %s — open settings (%s) to update", notice.LatestVersion, k), false)
				} else {
					m.setToast(fmt.Sprintf("Update available: %s — open settings to update", notice.LatestVersion), false)
				}
			case !tools.IsComparableVersion(notice.CurrentVersion):
				m.setToast(fmt.Sprintf("Latest release is %s - this build has no release version", notice.LatestVersion), false)
			default:
				m.setToast(fmt.Sprintf("dispatch is up to date (%s)", notice.LatestVersion), false)
			}
		}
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
		s.statusMsg = fmt.Sprintf("Update available: %s", notice.LatestVersion)
	case notice.UpdateAvail:
		s.statusMsg = fmt.Sprintf("Update available: %s - press enter to copy update command", notice.LatestVersion)
	case !tools.IsComparableVersion(notice.CurrentVersion):
		s.statusMsg = fmt.Sprintf("Latest release is %s - this build has no release version", notice.LatestVersion)
	default:
		s.statusMsg = fmt.Sprintf("dispatch is up to date (latest release %s)", notice.LatestVersion)
	}
	return m, nil
}

func (m *Model) renderFooter(width int) string {
	avail := maxInt(16, width-2)
	line := m.footerLine()
	bar := renderFooterBar(m.styles, avail, line, m.toastText, m.toastErr, m.toastCLI, m.hintFor(cmdMessages, m.app()))
	if m.toastText == "" && m.updateNotice != nil && m.updateNotice.UpdateAvail {
		line.settings = ""
		bar = joinFooterPill(m.styles, avail, line, m.styles.selectionPill, m.updatePillLabel(avail), "", false)
	}
	return lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(" " + bar)
}

func (m *Model) updatePillLabel(width int) string {
	label := "↑ " + m.updateNotice.LatestVersion
	if m.computeLayout().stacked {
		if width-lipgloss.Width(m.styles.selectionPill.Render(label)) < updatePillHintRoom {
			return "↑"
		}
		return label
	}
	if m.updateNotice.CanSelfUpdate {
		if hint := m.hintFor(cmdUpdateDispatch, m.app()); hint != "" {
			label += " · " + hint
		}
	}
	if hint := m.hintFor(cmdSettings, m.app()); hint != "" {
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
	if m.updatingDispatch != nil && *m.updatingDispatch {
		m.statusMsg = "Dispatch update already in progress..."
		return nil
	}
	info := m.dispatchInstallInfo()
	if !info.CanSelfUpdate {
		m.statusMsg = "dispatch does not update this install itself - press enter to copy update command"
		return nil
	}
	ctx, seq := m.req.begin(requestTimeoutTool)
	if m.updatingDispatch != nil {
		*m.updatingDispatch = true
	}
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
	if !res.CanSelfUpdate {
		return "dispatch does not update this install itself - press enter to copy update command", ""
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
