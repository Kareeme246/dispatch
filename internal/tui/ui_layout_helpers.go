package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	minTerminalWidth  = 32
	minTerminalHeight = 8

	stackedBelowWidth = 72
	shortBelowHeight  = 14
)

func renderTerminalTooSmall(width, height int) string {
	w := maxInt(1, width)
	h := maxInt(1, height)
	message := fmt.Sprintf("terminal too small: need at least %dx%d (now %dx%d)", minTerminalWidth, minTerminalHeight, width, height)
	if lipgloss.Width(message) > w {
		message = fmt.Sprintf("terminal too small: need %dx%d (now %dx%d)", minTerminalWidth, minTerminalHeight, width, height)
	}
	if lipgloss.Width(message) > w {
		message = fmt.Sprintf("terminal too small: %dx%d (now %dx%d)", minTerminalWidth, minTerminalHeight, width, height)
	}
	if lipgloss.Width(message) > w {
		message = truncateText(message, w)
	}
	return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, message)
}

func hostShortReason(h model.HostMetrics) string {
	verdict := strings.ToLower(strings.TrimSpace(h.Verdict))
	if verdict == "unreachable" || verdict == "offline" {
		return "unreachable"
	}
	reason := strings.TrimSpace(h.Reason)
	if reason != "" {
		lower := strings.ToLower(reason)
		switch {
		case strings.Contains(lower, "unreachable"), strings.Contains(lower, "offline"):
			return "unreachable"
		case strings.HasPrefix(lower, "configured"):
			return "configured"
		case strings.Contains(lower, "local host"):
			return "local"
		}
		if idx := strings.IndexAny(reason, " ("); idx > 0 {
			reason = strings.TrimSpace(reason[:idx])
		}
		return reason
	}
	switch verdict {
	case "", "free", "ok", "healthy", "unknown":
		return ""
	default:
		return verdict
	}
}
