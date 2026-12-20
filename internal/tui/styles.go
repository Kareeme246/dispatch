package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	colorPrimary   = "#38bdf8"
	colorAccent    = "#818cf8"
	colorWorking   = "#06b6d4"
	colorFinished  = "#3b82f6"
	colorBlocked   = "#eab308"
	colorFailed    = "#ef4444"
	colorIdle      = "#6b7280"
	colorQueued    = "#f59e0b"
	colorProvision = "#d946ef"
	colorParked    = "#fb923c"
	colorGreen     = "#22c55e"
	colorBorder    = "#374151"
	colorText      = "#e5e7eb"
	colorMuted     = "#9ca3af"
	colorDim       = "#6b7280"
	colorSelectBg  = "#1e293b"
)

const paneGutter = 1

type styles struct {
	paneTitleAct     lipgloss.Style
	paneTitleInact   lipgloss.Style
	dividerMuted     lipgloss.Style
	dividerActive    lipgloss.Style
	sectionLabel     lipgloss.Style
	syncTag          lipgloss.Style
	rowNormal        lipgloss.Style
	rowSelected      lipgloss.Style
	rowMuted         lipgloss.Style
	rowAdd           lipgloss.Style
	rowAddSelected   lipgloss.Style
	tabActive        lipgloss.Style
	tabInactive      lipgloss.Style
	badgeIssue       lipgloss.Style
	badgePriority    lipgloss.Style
	badgeP0          lipgloss.Style
	badgeP1          lipgloss.Style
	hostFree         lipgloss.Style
	hostBusy         lipgloss.Style
	hostSaturated    lipgloss.Style
	hostUnknown      lipgloss.Style
	previewTitle     lipgloss.Style
	previewMeta      lipgloss.Style
	previewBody      lipgloss.Style
	footerKeys       lipgloss.Style
	toastInfo        lipgloss.Style
	toastErr         lipgloss.Style
	toastCLI         lipgloss.Style
	modalBox         lipgloss.Style
	modalTitle       lipgloss.Style
	modalSubtitle    lipgloss.Style
	modalErr         lipgloss.Style
	modalHint        lipgloss.Style
	settingsBox      lipgloss.Style
	settingsTitle    lipgloss.Style
	settingsTabAct   lipgloss.Style
	settingsTabInact lipgloss.Style
	settingsTabBadge lipgloss.Style
	settingsRule     lipgloss.Style
	settingsSection  lipgloss.Style
	settingsRowSel   lipgloss.Style
	settingsBtnPrim  lipgloss.Style
	settingsBtnSec   lipgloss.Style
	stepDone         lipgloss.Style
	stepCurrent      lipgloss.Style
	stepPending      lipgloss.Style
	chainArrowDone   lipgloss.Style
	chainArrowMuted  lipgloss.Style
	checkEnabled     lipgloss.Style
	checkDisabled    lipgloss.Style
	badgeGit         lipgloss.Style
	badgeAuto        lipgloss.Style
	badgeWarn        lipgloss.Style
	detailLabel      lipgloss.Style
	detailValue      lipgloss.Style
	errorLine        lipgloss.Style
}

func defaultStyles() styles {
	return styles{
		paneTitleAct: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color(colorPrimary)),
		paneTitleInact: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color(colorMuted)),
		dividerMuted: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorBorder)),
		dividerActive: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorPrimary)),
		sectionLabel: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color(colorAccent)),
		syncTag: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorDim)),
		rowNormal: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorText)),
		rowSelected: lipgloss.NewStyle().
			Background(lipgloss.Color(colorSelectBg)).
			Foreground(lipgloss.Color("#ffffff")).
			Bold(true),
		rowMuted: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorMuted)),
		rowAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorPrimary)),
		rowAddSelected: lipgloss.NewStyle().
			Background(lipgloss.Color(colorSelectBg)).
			Foreground(lipgloss.Color(colorPrimary)).
			Bold(true),
		tabActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#0f172a")).
			Background(lipgloss.Color(colorPrimary)).
			Padding(0, 1),
		tabInactive: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorMuted)).
			Padding(0, 1),
		badgeIssue: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorAccent)).
			Bold(true),
		badgePriority: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorQueued)).
			Bold(true),
		badgeP0: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorFailed)).
			Bold(true),
		badgeP1: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorBlocked)).
			Bold(true),
		hostFree: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorGreen)).
			Bold(true),
		hostBusy: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorBlocked)).
			Bold(true),
		hostSaturated: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorFailed)).
			Bold(true),
		hostUnknown: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorDim)),
		previewTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color(colorText)),
		previewMeta: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorMuted)),
		previewBody: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorText)),
		footerKeys: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorMuted)),
		toastInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorGreen)).
			Bold(true),
		toastErr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorFailed)).
			Bold(true),
		toastCLI: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorPrimary)),
		modalBox: lipgloss.NewStyle().
			Border(lipgloss.DoubleBorder()).
			BorderForeground(lipgloss.Color(colorPrimary)).
			Padding(1, 2),
		modalTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color(colorPrimary)),
		modalSubtitle: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorMuted)),
		modalErr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorFailed)).
			Bold(true),
		modalHint: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorDim)),
		settingsBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(colorAccent)),
		settingsTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color(colorText)),
		settingsTabAct: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#0f172a")).
			Background(lipgloss.Color(colorAccent)),
		settingsTabInact: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorMuted)),
		settingsTabBadge: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color(colorAccent)),
		settingsRule: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorBorder)),
		settingsSection: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color(colorText)),
		settingsRowSel: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#0f172a")).
			Background(lipgloss.Color(colorAccent)),
		settingsBtnPrim: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#0f172a")).
			Background(lipgloss.Color(colorAccent)),
		settingsBtnSec: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color(colorText)).
			Background(lipgloss.Color(colorSelectBg)),
		stepDone: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorGreen)),
		stepCurrent: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorPrimary)).
			Bold(true),
		stepPending: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorDim)),
		chainArrowDone: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorGreen)),
		chainArrowMuted: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorDim)),
		checkEnabled: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorGreen)).
			Bold(true),
		checkDisabled: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorDim)),
		badgeGit: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorGreen)).
			Bold(true),
		badgeAuto: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorPrimary)),
		badgeWarn: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorBlocked)),
		detailLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorMuted)).
			Bold(true),
		detailValue: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorText)),
		errorLine: lipgloss.NewStyle().
			Foreground(lipgloss.Color(colorFailed)),
	}
}

func statusColorHex(status model.RunStatus) string {
	switch status {
	case model.RunWorking:
		return colorWorking
	case model.RunFinished:
		return colorFinished
	case model.RunBlocked:
		return colorBlocked
	case model.RunFailed:
		return colorFailed
	case model.RunIdle:
		return colorIdle
	case model.RunQueued:
		return colorQueued
	case model.RunProvisioning:
		return colorProvision
	case model.RunCancelled:
		return colorDim
	case model.RunParked:
		return colorParked
	default:
		return colorIdle
	}
}

func statusStyle(status model.RunStatus) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(statusColorHex(status)))
}

func renderStatusIcon(status model.RunStatus, spinnerView string) string {
	st := statusStyle(status)
	switch status {
	case model.RunWorking:
		frame := strings.TrimSpace(spinnerView)
		if frame == "" {
			frame = "⠋"
		}
		return st.Render(frame)
	case model.RunFinished:
		return st.Render("✓")
	case model.RunBlocked:
		return st.Render("●")
	case model.RunFailed:
		return st.Render("✗")
	case model.RunParked:
		return st.Render("‖")
	case model.RunIdle:
		return st.Render("○")
	case model.RunQueued:
		return st.Render("◷")
	case model.RunProvisioning:
		return st.Render("◌")
	case model.RunCancelled:
		return st.Render("×")
	default:
		return st.Render("○")
	}
}

func renderRunStatusBadge(run model.Run, spinnerView string, st styles) string {
	icon := renderStatusIcon(run.Status, spinnerView)
	if run.Status == model.RunQueued {
		badge := run.Priority.Badge()
		bStyle := st.badgePriority
		switch run.Priority {
		case model.PriorityCritical:
			bStyle = st.badgeP0
		case model.PriorityHigh:
			bStyle = st.badgeP1
		}
		return icon + " " + bStyle.Render(badge)
	}
	return icon
}

func formatIssueBadge(source string, issueID string) string {
	src := strings.ToLower(strings.TrimSpace(source))
	prefix := src
	switch src {
	case "github", "":
		prefix = "gh"
	case "linear":
		if id := strings.TrimSpace(issueID); id != "" {
			return id
		}
		prefix = "lin"
	}
	id := strings.TrimPrefix(strings.TrimSpace(issueID), "#")
	if id == "" {
		return prefix
	}
	return fmt.Sprintf("%s#%s", prefix, id)
}

func truncateText(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	var b strings.Builder
	curW := 0
	targetW := maxWidth - 1
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if curW+rw > targetW {
			break
		}
		b.WriteRune(r)
		curW += rw
	}
	return b.String() + "…"
}

func wrapText(s string, maxWidth int) []string {
	if maxWidth <= 0 {
		return []string{""}
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	rawLines := strings.Split(s, "\n")
	out := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		trimmed := strings.TrimRight(raw, " \t")
		if trimmed == "" {
			out = append(out, "")
			continue
		}
		words := strings.Fields(trimmed)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		cur := ""
		curLen := 0
		for _, w := range words {
			wRunes := []rune(w)
			if len(wRunes) > maxWidth {
				if cur != "" {
					out = append(out, cur)
					cur = ""
					curLen = 0
				}
				for len(wRunes) > maxWidth {
					out = append(out, string(wRunes[:maxWidth]))
					wRunes = wRunes[maxWidth:]
				}
				if len(wRunes) > 0 {
					cur = string(wRunes)
					curLen = len(wRunes)
				}
				continue
			}
			if cur == "" {
				cur = w
				curLen = len(wRunes)
				continue
			}
			if curLen+1+len(wRunes) <= maxWidth {
				cur += " " + w
				curLen += 1 + len(wRunes)
			} else {
				out = append(out, cur)
				cur = w
				curLen = len(wRunes)
			}
		}
		if cur != "" {
			out = append(out, cur)
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func providerDisplayName(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "github":
		return "GitHub"
	case "linear":
		return "Linear"
	default:
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return "Issues"
		}
		return strings.ToUpper(trimmed[:1]) + trimmed[1:]
	}
}

func verdictStyle(verdict string, st styles) lipgloss.Style {
	switch strings.ToLower(strings.TrimSpace(verdict)) {
	case "free", "ok", "healthy":
		return st.hostFree
	case "busy", "moderate", "warn":
		return st.hostBusy
	case "saturated", "critical", "unreachable", "offline":
		return st.hostSaturated
	default:
		return st.hostUnknown
	}
}
