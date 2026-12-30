package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
)

const helpPageRows = 8

type helpRow struct {
	keys, about string
}

func renderHelpSection(st styles, title string, rows []helpRow, keyCol int, width int) []string {
	lines := []string{st.overlaySection.Render(" " + title)}
	aboutWidth := maxInt(10, width-keyCol-2)
	for _, row := range rows {
		keys := row.keys
		for _, about := range wrapText(row.about, aboutWidth) {
			lines = append(lines,
				st.overlayLine.Render(" ")+
					st.overlayAuto.Render(padRight(truncateText(keys, keyCol-1), keyCol))+
					st.overlayLine.Render(about),
			)
			keys = ""
		}
	}
	return lines
}

var helpDialogRows = []helpRow{
	{keys: "enter", about: "Confirm, toggle, or go on"},
	{keys: "esc", about: "Go back, cancel, or close"},
	{keys: "j/k", about: "Move in a list"},
	{keys: "q/e", about: "Switch section, or go back a step"},
	{keys: "tab", about: "Next form field"},
	{keys: "r", about: "Try again after a failed load"},
	{keys: "J/K", about: "Dispatch: scroll the issue"},
	{keys: "o", about: "Dispatch: open the issue link"},
	{keys: "x", about: "Dispatch: cancel"},
	{keys: "y", about: "Dispatch: start the agent"},
	{keys: "^S/^D", about: "New issue: create / create and dispatch"},
	{keys: "o/y/O", about: "Linear OAuth link: make / copy / open"},
}

func helpRows(km keyMap, section commandSection) []helpRow {
	var rows []helpRow
	for _, c := range commandTable {
		place, ok := c.inSection(section)
		if !ok {
			continue
		}
		about := c.label
		if section == sectionDetail {
			if strings.HasPrefix(string(c.id), "run.") {
				about = "Run: " + lowerFirst(about)
			} else if strings.HasPrefix(string(c.id), "issue.") {
				about = "Issue: " + lowerFirst(about)
			}
		}
		if keys := helpKeys(km, place.ctx, c); keys != "" {
			rows = append(rows, helpRow{keys: keys, about: about})
		}
	}
	return rows
}

func lowerFirst(text string) string {
	if text == "" {
		return ""
	}
	return strings.ToLower(text[:1]) + text[1:]
}

func helpKeys(km keyMap, ctx keyContext, c command) string {
	if c.pair != "" {
		return pairText(km.first(ctx, c.action), km.first(ctx, c.pair))
	}
	keys := km.helpKeysFor(ctx, c.action)
	shown := make([]string, 0, len(keys))
	for _, key := range keys {
		shown = append(shown, keyText(key))
	}
	return strings.Join(shown, " / ")
}

func renderHelpOverlay(st styles, km keyMap, keysPath string, maxWidth int, maxHeight int, scroll *int) string {
	const keyCol = 15

	keysDir := shortenHome(filepath.Dir(keysPath))
	notes := func(width int) []string {
		var lines []string
		for _, note := range []string{
			"dialog keys are fixed; keymap overrides apply to workspace, detail, inbox, trace and wizard",
			"override " + filepath.Base(keysPath) + " in " + keysDir,
			"in [keys.main] [keys.detail] [keys.inbox] [keys.trace] [keys.wizard]",
			"set an action to \"no_op\" to unbind it",
			fmt.Sprintf("needs a terminal of at least %dx%d", minTerminalWidth, minTerminalHeight),
			"sidebar ● marks another project with waiting runs",
		} {
			for _, line := range wrapText(note, maxInt(1, width-2)) {
				lines = append(lines, st.overlayMuted.Render(" "+line))
			}
		}
		return lines
	}

	boxWidth := overlayWidthWide
	if maxWidth >= 120 {
		boxWidth = 114
	}
	boxWidth, innerWidth := resolveOverlayWidths(boxWidth, maxWidth)

	sections := func(width int, list ...commandSection) []string {
		titles := map[commandSection]string{
			sectionWorkspace: "workspace", sectionAgents: "agents", sectionNeedsYou: "needs you",
			sectionIssues: "issues", sectionHistory: "history", sectionTrace: "history trace", sectionDetail: "detail views",
		}
		var out []string
		for _, section := range list {
			if len(out) > 0 {
				out = append(out, "")
			}
			out = append(out, renderHelpSection(st, titles[section], helpRows(km, section), keyCol, width)...)
		}
		return out
	}

	var body []string
	if innerWidth >= 96 {
		colWidth := (innerWidth - 3) / 2
		rightWidth := innerWidth - colWidth - 3

		left := sections(colWidth, sectionWorkspace, sectionAgents, sectionNeedsYou)
		right := append(notes(rightWidth), "")
		right = append(right, sections(rightWidth, sectionIssues, sectionHistory, sectionTrace, sectionDetail)...)
		right = append(right, "")
		right = append(right, renderHelpSection(st, "dialogs & dispatch", helpDialogRows, keyCol, rightWidth)...)

		for i := range maxInt(len(left), len(right)) {
			l, r := "", ""
			if i < len(left) {
				l = left[i]
			}
			if i < len(right) {
				r = right[i]
			}
			body = append(body, overlayPadLine(st, l, colWidth)+st.overlayLine.Render(" │ ")+overlayPadLine(st, r, rightWidth))
		}
	} else {
		body = append(body, sections(innerWidth, sectionWorkspace, sectionAgents, sectionNeedsYou, sectionIssues, sectionHistory, sectionTrace, sectionDetail)...)
		body = append(body, "")
		body = append(body, renderHelpSection(st, "dialogs & dispatch", helpDialogRows, keyCol, innerWidth)...)
		body = append(body, "")
		body = append(body, notes(innerWidth)...)
	}

	hint := ""
	maxBody := maxInt(3, overlayRoom(maxHeight))
	if len(body) > maxBody {
		*scroll = maxInt(0, minInt(*scroll, len(body)-maxBody))
		move := keyHint(pairText(km.first(ctxMain, actMoveDown), km.first(ctxMain, actMoveUp)), "scroll")
		hint = joinHints(move, fmt.Sprintf("%d-%d of %d", *scroll+1, *scroll+maxBody, len(body)))
		body = body[*scroll : *scroll+maxBody]
	} else {
		*scroll = 0
	}

	return renderOverlayFrame(st, overlaySpec{
		title:        "key bindings",
		body:         body,
		hint:         hint,
		cancelLabel:  " esc close ",
		minBodyLines: 10,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
	})
}

func (m *Model) updateHelp(key string) {
	action := m.keys.action(ctxMain, key)
	switch {
	case key == "esc" || key == "enter" || action == actHelp:
		m.showHelp, m.helpScroll = false, 0
	case action == actMoveDown:
		m.helpScroll++
	case action == actMoveUp:
		m.helpScroll--
	case action == actTop:
		m.helpScroll = 0
	case action == actBottom:
		m.helpScroll = 1 << 20
	case key == "pgdown" || key == "ctrl+d":
		m.helpScroll += helpPageRows
	case key == "pgup" || key == "ctrl+u":
		m.helpScroll -= helpPageRows
	}
}

func (m *Model) keysPath() string {
	base := ""
	if m.cfg != nil {
		base = strings.TrimSpace(m.cfg.BaseDir)
	}
	if base == "" {
		base = config.DefaultBaseDir()
	}
	return shortenHome(filepath.Join(base, "keys.toml"))
}
