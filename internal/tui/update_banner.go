package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
}

func isTUITestBinary() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return strings.HasSuffix(filepath.Base(exe), ".test")
}

func (m *Model) checkUpdateOnInitCmd() tea.Cmd {
	if m.toolMgr == nil || m.cfg == nil || !m.cfg.Updates.CheckEnabled() || isTUITestBinary() || tools.IsDevVersion(m.version) {
		return nil
	}
	return checkUpdateCmd("init", m.toolMgr, m.cfg.UpdateCheckPath(), m.version, false)
}

func checkUpdateCmd(source string, mgr *tools.Manager, cachePath, version string, force bool) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return updateCheckDoneMsg{source: source, forced: force}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		notice := mgr.CheckUpdateCached(ctx, cachePath, version, tools.DefaultUpdateCheckTTL, force)
		return updateCheckDoneMsg{source: source, notice: notice, forced: force}
	}
}

func selfUpdateWithVersionCmd(source string, mgr *tools.Manager, version, cachePath string) tea.Cmd {
	return func() tea.Msg {
		if mgr == nil {
			return toolActionDoneMsg{source: source, action: "self-update", err: fmt.Errorf("tool manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		res, err := mgr.SelfUpdateWithOptions(ctx, tools.SelfUpdateOptions{
			CurrentVersion: version,
			CachePath:      cachePath,
		})
		return toolActionDoneMsg{source: source, action: "self-update", selfUpdate: &res, err: err}
	}
}

func (m *Model) handleUpdateCheckDone(msg updateCheckDoneMsg) (tea.Model, tea.Cmd) {
	if msg.notice != nil {
		m.updateNotice = msg.notice
	}
	if m.settingsModal != nil {
		if msg.notice != nil {
			m.settingsModal.updateNotice = msg.notice
		}
		if msg.source == "settings" {
			m.settingsModal.busy = false
			m.settingsModal.busyText = ""
			m.settingsModal.errText = ""
			switch {
			case msg.notice == nil:
				m.settingsModal.errText = "Could not check latest dispatch release"
			case msg.notice.UpdateAvail:
				m.settingsModal.statusMsg = fmt.Sprintf("Update available: %s — run: %s", msg.notice.LatestVersion, msg.notice.UpdateCommand)
			default:
				m.settingsModal.statusMsg = fmt.Sprintf("dispatch is up to date (%s)", msg.notice.LatestVersion)
			}
		}
	}
	return m, nil
}

func (m *Model) renderFooter(width int) string {
	avail := maxInt(16, width-2)
	bar := " " + renderFooterWithUpdate(m.styles, avail, m.footerHints(), m.toastText, m.toastErr, m.toastCLI, m.updateNotice)
	return lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(bar)
}

func renderFooterWithUpdate(st styles, width int, hints string, toastText string, toastErr bool, toastCLI string, notice *tools.UpdateNotice) string {
	if width <= 0 {
		return ""
	}
	if toastText != "" || notice == nil || !notice.UpdateAvail {
		return renderFooterBar(st, width, hints, toastText, toastErr, toastCLI)
	}
	pill := st.selectionPill.Render("↑ " + notice.LatestVersion + " (, tools)")
	pillW := lipgloss.Width(pill)
	if pillW >= width-8 {
		return st.selectionPill.Width(width).MaxHeight(1).Render(truncateText("↑ "+notice.LatestVersion+" (, tools)", maxInt(8, width-4)))
	}
	hintBudget := width - pillW - 2
	left := st.footerKeys.Render(truncateText(hints, hintBudget))
	gap := width - lipgloss.Width(left) - pillW
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + pill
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
		return tools.InstallInfo{Method: tools.InstallMethodUnknown, CanSelfUpdate: true}
	}
	return m.toolMgr.DetectInstall(m.dispatchVersion())
}

func (m *harnessSettingsModal) dispatchUpdateAvailable() bool {
	return m.updateNotice != nil && m.updateNotice.UpdateAvail
}

func (m *harnessSettingsModal) handleDispatchUpdateKey(key string) (tea.Cmd, bool) {
	if key == "c" {
		m.busy = true
		m.busyText = "Checking for dispatch updates..."
		m.statusMsg = ""
		return checkUpdateCmd("settings", m.toolMgr, m.dispatchCachePath(), m.dispatchVersion(), true), true
	}
	if m.toolCursor != 0 || (key != "enter" && key != "u") {
		return nil, false
	}
	return m.triggerDispatchUpdate(), true
}

func (m *harnessSettingsModal) triggerDispatchUpdate() tea.Cmd {
	info := m.dispatchInstallInfo()
	if !info.CanSelfUpdate {
		reason := info.Reason
		if reason == "" {
			reason = "manual update required"
		}
		if info.UpdateCommand != "" {
			m.statusMsg = fmt.Sprintf("%s — run: %s", reason, info.UpdateCommand)
		} else {
			m.statusMsg = reason
		}
		return nil
	}
	m.busy = true
	m.busyText = "Updating dispatch..."
	m.statusMsg = ""
	return selfUpdateWithVersionCmd("settings", m.toolMgr, m.dispatchVersion(), m.dispatchCachePath())
}

func formatSelfUpdateResult(res *tools.SelfUpdateResult, err error) (string, string) {
	if err != nil {
		return "", fmt.Sprintf("dispatch update failed: %v", err)
	}
	if res.Updated {
		if res.LatestVersion != "" {
			return fmt.Sprintf("Updated dispatch to %s (%s) — restart TUI/daemon", res.LatestVersion, res.Method), ""
		}
		return fmt.Sprintf("Updated dispatch (%s) — restart TUI/daemon", res.Method), ""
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
	desc := "· Dispatch CLI & TUI"
	switch {
	case notice != nil && notice.UpdateAvail:
		state = checkWarnState
		tagStyle = st.overlayWarn
		if strings.TrimSpace(version) != "" && version != "dev" {
			desc = fmt.Sprintf("· %s → %s available", version, notice.LatestVersion)
		} else {
			desc = fmt.Sprintf("· %s available", notice.LatestVersion)
		}
	case notice != nil && notice.LatestVersion != "":
		if strings.TrimSpace(version) != "" && version != "dev" {
			desc = fmt.Sprintf("· %s (up to date)", version)
		} else {
			desc = fmt.Sprintf("· latest %s", notice.LatestVersion)
		}
	case strings.TrimSpace(version) != "" && version != "dev":
		desc = fmt.Sprintf("· %s · Dispatch CLI & TUI", version)
	}
	descBudget := maxInt(8, innerWidth-len(tag)-20)
	descText := truncateText(desc, descBudget)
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

func renderDispatchUpdateDetail(st styles, innerWidth int, version string, info tools.InstallInfo, notice *tools.UpdateNotice) []string {
	method := string(info.Method)
	if method == "" {
		method = string(tools.InstallMethodUnknown)
	}
	verSummary := "version: " + version
	if strings.TrimSpace(version) == "" {
		verSummary = "version: dev"
	}
	if notice != nil && notice.LatestVersion != "" {
		if notice.UpdateAvail {
			verSummary += " → " + notice.LatestVersion + " (update available)"
		} else {
			verSummary += " (up to date)"
		}
	}
	lines := []string{
		"",
		st.overlaySection.Render(" dispatch update"),
		st.overlayMuted.Render(truncateText(" "+verSummary+" · method: "+method, innerWidth)),
	}
	if cmd := strings.TrimSpace(info.UpdateCommand); cmd != "" {
		lines = append(lines, st.overlayAuto.Render(truncateText(" run: "+cmd, innerWidth)))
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
