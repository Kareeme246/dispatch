package tui

import (
	"fmt"
	"strings"
)

type checkState int

const (
	checkNone checkState = iota
	checkEnabledState
	checkDisabledState
	checkWarnState
)

func (c checkState) box() string {
	if c == checkEnabledState {
		return "[x]"
	}
	return "[ ]"
}

func renderOverlayChoiceRow(st styles, innerWidth int, plain string, selected bool) string {
	if selected {
		text := truncateText(" ▸ "+plain, innerWidth)
		return st.overlayRowSel.Width(innerWidth).Render(text)
	}
	return overlayPadLine(st, st.overlayLine.Render(truncateText("   "+plain, innerWidth)), innerWidth)
}

func renderOverlayCheckRow(
	st styles,
	innerWidth int,
	state checkState,
	label string,
	labelWidth int,
	metaPlain string,
	metaStyled string,
	selected bool,
) string {
	glyph := " "
	switch state {
	case checkEnabledState:
		glyph = "✓"
	case checkDisabledState, checkWarnState:
		glyph = "○"
	}

	paddedLabel := label
	if labelWidth > 0 && len(label) < labelWidth {
		paddedLabel = fmt.Sprintf("%-*s", labelWidth, label)
	}

	if selected {
		var body string
		if state == checkNone {
			body = paddedLabel
		} else {
			body = glyph + "  " + paddedLabel
		}
		if metaPlain != "" {
			body += "  " + metaPlain
		}
		text := truncateText(" ▸ "+body, innerWidth)
		return st.overlayRowSel.Width(innerWidth).Render(text)
	}

	var prefix string
	switch state {
	case checkEnabledState:
		prefix = st.overlayLine.Render("   ") + st.overlayDone.Render("✓") + st.overlayLine.Render("  ")
	case checkDisabledState:
		prefix = st.overlayLine.Render("   ") + st.overlayDim.Render("○") + st.overlayLine.Render("  ")
	case checkWarnState:
		prefix = st.overlayLine.Render("   ") + st.overlayWarn.Render("○") + st.overlayLine.Render("  ")
	default:
		prefix = st.overlayLine.Render("   ")
	}

	line := prefix + st.overlayLine.Render(paddedLabel)
	if metaStyled != "" {
		line += st.overlayLine.Render("  ") + metaStyled
	} else if metaPlain != "" {
		budget := maxInt(6, innerWidth-len(paddedLabel)-10)
		line += st.overlayLine.Render("  ") + st.overlayMuted.Render(truncateText(metaPlain, budget))
	}
	return overlayPadLine(st, line, innerWidth)
}

func handleListNavKey(key string, cursor *int, count int) bool {
	if count <= 0 {
		*cursor = 0
		return false
	}
	switch key {
	case "j", "down":
		if *cursor < count-1 {
			*cursor++
		}
		return true
	case "k", "up":
		if *cursor > 0 {
			*cursor--
		}
		return true
	case "g":
		*cursor = 0
		return true
	case "G":
		*cursor = count - 1
		return true
	default:
		return false
	}
}

func clampScrollWindow(cursor int, offset int, total int, visible int) int {
	if visible <= 0 || total <= visible {
		return 0
	}
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+visible {
		offset = cursor - visible + 1
	}
	maxOffset := total - visible
	if offset > maxOffset {
		offset = maxOffset
	}
	if offset < 0 {
		offset = 0
	}
	return offset
}

func padMetaGap(st styles, parts ...string) string {
	nonEmpty := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	return strings.Join(nonEmpty, st.overlayLine.Render(" "))
}
