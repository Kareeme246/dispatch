package tui

import (
	"fmt"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const settingsTabAbout settingsTab = settingsTabWorkflow + 1

func formatTopRightVersion(version string) string {
	v := strings.TrimSpace(version)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "v") || tools.IsDevVersion(v) {
		return v
	}
	if _, ok := tools.ParseSemver(v); ok {
		return "v" + v
	}
	return v
}

func renderTopRightHeader(st styles, left string, width int, version string) string {
	verLabel := formatTopRightVersion(version)
	if verLabel == "" || width <= 0 {
		return left
	}
	badge := st.syncTag.Render(verLabel)
	leftW := lipgloss.Width(left)
	badgeW := lipgloss.Width(badge)
	if leftW+badgeW+2 > width {
		return left
	}
	return left + strings.Repeat(" ", width-leftW-badgeW) + badge
}

func (m *harnessSettingsModal) dispatchCommit() string {
	if m.cfg != nil && strings.TrimSpace(m.cfg.AppCommit) != "" {
		return strings.TrimSpace(m.cfg.AppCommit)
	}
	return "none"
}

func (m *harnessSettingsModal) dispatchDate() string {
	if m.cfg != nil && strings.TrimSpace(m.cfg.AppDate) != "" {
		return strings.TrimSpace(m.cfg.AppDate)
	}
	return "unknown"
}

func (m *harnessSettingsModal) updateAboutTab(keyMsg tea.KeyMsg) (bool, bool, bool, tea.Cmd) {
	switch keyMsg.String() {
	case "c":
		m.busy = true
		m.busyText = "Checking for dispatch updates..."
		m.statusMsg = ""
		return false, false, false, checkUpdateCmd("settings", m.toolMgr, m.dispatchCachePath(), m.dispatchVersion(), true)
	case "enter", "u":
		return false, false, false, m.triggerDispatchUpdate()
	case "o":
		return true, false, true, nil
	}
	return false, false, false, nil
}

func (m *harnessSettingsModal) renderAboutTab(st styles, innerWidth int) ([]string, string, string) {
	info := m.dispatchInstallInfo()
	ver := m.dispatchVersion()
	verStyled := st.overlayLine.Render(ver)
	if m.updateNotice != nil && m.updateNotice.LatestVersion != "" {
		if m.updateNotice.UpdateAvail {
			verStyled = st.overlayWarn.Render(fmt.Sprintf("%s → %s available", ver, m.updateNotice.LatestVersion))
		} else {
			verStyled = st.overlayDone.Render(fmt.Sprintf("%s (up to date)", ver))
		}
	}

	binPath := strings.TrimSpace(info.BinaryPath)
	if binPath == "" {
		binPath = axi.BinaryPath()
	} else {
		binPath = shortenHome(binPath)
	}

	method := string(info.Method)
	if method == "" {
		method = string(tools.InstallMethodUnknown)
	}

	configDir := ""
	if m.cfg != nil && strings.TrimSpace(m.cfg.BaseDir) != "" {
		configDir = shortenHome(m.cfg.BaseDir)
	}

	body := []string{
		st.overlaySection.Render(" about dispatch"),
		st.overlaySubtitle.Render(truncateText(" version, build metadata, and installation details", innerWidth)),
		"",
		renderAboutRow(st, innerWidth, "version", verStyled),
		renderAboutRow(st, innerWidth, "commit", st.overlayLine.Render(m.dispatchCommit())),
		renderAboutRow(st, innerWidth, "built", st.overlayLine.Render(m.dispatchDate())),
		renderAboutRow(st, innerWidth, "runtime", st.overlayLine.Render(fmt.Sprintf("%s (%s/%s)", runtime.Version(), runtime.GOOS, runtime.GOARCH))),
		renderAboutRow(st, innerWidth, "install", st.overlayAuto.Render(method)),
		renderAboutRow(st, innerWidth, "binary", st.overlayMuted.Render(truncateText(binPath, maxInt(10, innerWidth-14)))),
	}
	if configDir != "" {
		body = append(body, renderAboutRow(st, innerWidth, "config", st.overlayMuted.Render(truncateText(configDir, maxInt(10, innerWidth-14)))))
	}
	if cmd := strings.TrimSpace(info.UpdateCommand); cmd != "" {
		body = append(body, renderAboutRow(st, innerWidth, "update", st.overlayAuto.Render(truncateText(cmd, maxInt(10, innerWidth-14)))))
	}
	body = append(body, renderAboutRow(st, innerWidth, "repo", st.overlayMuted.Render("https://github.com/"+tools.RepoSlug)))

	primary := " ↵ update "
	if !info.CanSelfUpdate {
		primary = " ↵ command "
	}
	return body, "q/e section  c check updates  u update  o setup", primary
}

func renderAboutRow(st styles, innerWidth int, label string, styledValue string) string {
	prefix := st.overlayMuted.Render(fmt.Sprintf(" %-10s ", label))
	return overlayPadLine(st, prefix+styledValue, innerWidth)
}
