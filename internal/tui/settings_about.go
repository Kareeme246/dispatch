package tui

import (
	"fmt"
	"runtime"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/tools"
)

const settingsTabAbout settingsTab = settingsTabWorkflow + 1

func displayVersion(version string) string {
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

func renderVersionBadge(st styles, version string, updateAvail bool) string {
	verLabel := displayVersion(tools.ShortVersion(version))
	if verLabel == "" {
		return ""
	}
	if updateAvail {
		return st.overlayWarn.Render(verLabel + " ↑")
	}
	return st.syncTag.Render(verLabel)
}

func renderTopRightHeader(st styles, left string, width int, version string, updateAvail bool) string {
	badge := renderVersionBadge(st, version, updateAvail)
	if badge == "" || width <= 0 {
		return left
	}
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

func (m *harnessSettingsModal) renderAboutTab(st styles, innerWidth int) ([]string, string, string) {
	info := m.dispatchInstallInfo()
	ver := m.dispatchVersion()
	verStyle := st.overlayLine
	switch {
	case m.dispatchUpdateAvailable():
		verStyle = st.overlayWarn
	case m.updateNotice != nil && tools.IsComparableVersion(ver):
		verStyle = st.overlayDone
	}
	verStyled := verStyle.Render(truncateText(dispatchVersionSummary(ver, m.updateNotice), maxInt(10, innerWidth-14)))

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
	body = append(body, renderAboutRow(st, innerWidth, "repo", st.overlayMuted.Render("https://github.com/"+tools.RepoSlug)))

	hint := "q/e tab · c check"
	primary := ""
	if m.dispatchUpdateAvailable() {
		if info.CanSelfUpdate {
			hint = "q/e tab · u update · c check"
			primary = " ↵ update "
		} else if strings.TrimSpace(info.UpdateCommand) != "" {
			hint = "q/e tab · u copy command · c check"
			primary = " ↵ copy command "
		}
	}
	return body, hint, primary
}

func renderAboutRow(st styles, innerWidth int, label string, styledValue string) string {
	prefix := st.overlayMuted.Render(fmt.Sprintf(" %-10s ", label))
	return overlayPadLine(st, prefix+styledValue, innerWidth)
}
