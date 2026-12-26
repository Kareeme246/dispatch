package tui

import (
	"fmt"
	"strings"
)

const helpPageRows = 8

type helpRowSpec struct {
	ctx     keyContext
	actions []keyAction
	literal string
	about   string
}

func formatHelpKeys(km keyMap, spec helpRowSpec) string {
	if spec.literal != "" {
		return spec.literal
	}
	seen := make(map[string]bool)
	var shown []string
	if len(spec.actions) > 1 {
		for _, act := range spec.actions {
			keys := km.helpKeysFor(spec.ctx, act)
			if len(keys) == 0 {
				continue
			}
			label := displayKey(keys[0])
			if !seen[label] {
				seen[label] = true
				shown = append(shown, label)
			}
		}
		return strings.Join(shown, " / ")
	}
	for _, act := range spec.actions {
		for _, k := range km.helpKeysFor(spec.ctx, act) {
			label := displayKey(k)
			if !seen[label] {
				seen[label] = true
				shown = append(shown, label)
			}
		}
	}
	return strings.Join(shown, " / ")
}

func renderHelpSection(st styles, km keyMap, title string, specs []helpRowSpec, keyCol int, width int) []string {
	rows := []string{st.overlaySection.Render(" " + title)}
	descBudget := maxInt(10, width-keyCol-2)
	for _, spec := range specs {
		label := formatHelpKeys(km, spec)
		if label == "" {
			continue
		}
		rows = append(rows,
			st.overlayLine.Render(" ")+
				st.overlayAuto.Render(fmt.Sprintf("%-*s", keyCol, truncateText(label, keyCol-1)))+
				st.overlayLine.Render(truncateText(spec.about, descBudget)),
		)
	}
	return rows
}

func renderHelpOverlay(st styles, km keyMap, maxWidth int, maxHeight int, scroll *int) string {
	const keyCol = 15

	workspaceSpecs := []helpRowSpec{
		{ctx: ctxMain, actions: []keyAction{actMoveDown, actMoveUp}, about: "Move down / up"},
		{ctx: ctxMain, actions: []keyAction{actTop, actBottom}, about: "Jump to top / bottom"},
		{ctx: ctxMain, actions: []keyAction{actFocusList}, about: "Move focus into main pane"},
		{ctx: ctxMain, actions: []keyAction{actPrevTab, actNextTab}, about: "Previous / next tab"},
		{ctx: ctxMain, actions: []keyAction{actOpen}, about: "Open selection"},
		{ctx: ctxMain, actions: []keyAction{actInfo}, about: "Show details of selection"},
		{ctx: ctxMain, actions: []keyAction{actRefresh}, about: "Refresh issues, hosts and daemon"},
		{ctx: ctxMain, actions: []keyAction{actSettings}, about: "Settings"},
		{ctx: ctxMain, actions: []keyAction{actAddHost}, about: "Add a host"},
		{ctx: ctxMain, actions: []keyAction{actMessages}, about: "Message log"},
		{ctx: ctxMain, actions: []keyAction{actHelp}, about: "Show key bindings"},
		{ctx: ctxMain, actions: []keyAction{actQuit}, about: "Quit"},
	}

	agentsSpecs := []helpRowSpec{
		{ctx: ctxMain, actions: []keyAction{actOpen}, about: "Jump to agent or inspect run"},
		{ctx: ctxMain, actions: []keyAction{actNewAgent}, about: "Start an agent without an issue"},
		{ctx: ctxMain, actions: []keyAction{actJumpToBlock}, about: "Jump to the agent's Rex block"},
		{ctx: ctxMain, actions: []keyAction{actSuspend}, about: "Suspend active run (keep worktree)"},
		{ctx: ctxMain, actions: []keyAction{actResume}, about: "Resume parked run in kept worktree"},
		{ctx: ctxMain, actions: []keyAction{actClose}, about: "Close run & clean up worktree"},
		{ctx: ctxMain, actions: []keyAction{actProxy}, about: "Open remote run's board or server"},
		{ctx: ctxMain, actions: []keyAction{actToggleFilter}, about: "Filter this project or all projects"},
		{ctx: ctxMain, actions: []keyAction{actInfo}, about: "Show run details"},
	}

	inboxSpecs := []helpRowSpec{
		{ctx: ctxMain, actions: []keyAction{actInbox, actFocusInbox}, about: "Current project's needs-you inbox"},
		{literal: "1-9", about: "Select a card"},
		{ctx: ctxInbox, actions: []keyAction{actApprove, actDeny}, about: "Approve / deny the prompt shown"},
		{ctx: ctxInbox, actions: []keyAction{actOpen}, about: "Open board or review, or jump"},
		{ctx: ctxInbox, actions: []keyAction{actScrollDown, actScrollUp}, about: "Scroll a long prompt"},
	}

	issuesSpecs := []helpRowSpec{
		{ctx: ctxMain, actions: []keyAction{actSelectIssue}, about: "Toggle issue for multi-issue dispatch"},
		{ctx: ctxMain, actions: []keyAction{actOpen, actDispatch}, about: "Dispatch selected issue(s)"},
		{ctx: ctxMain, actions: []keyAction{actCreateIssue}, about: "Create a new issue"},
		{ctx: ctxMain, actions: []keyAction{actNewAgent}, about: "Start an agent without an issue"},
		{ctx: ctxMain, actions: []keyAction{actClose}, about: "Close a dispatch issue"},
		{ctx: ctxMain, actions: []keyAction{actExploreIssue}, about: "Explore issue in full workspace"},
		{ctx: ctxMain, actions: []keyAction{actOpenBrowser}, about: "Open original issue in browser"},
		{ctx: ctxMain, actions: []keyAction{actInfo}, about: "Show issue details"},
	}

	historySpecs := []helpRowSpec{
		{ctx: ctxMain, actions: []keyAction{actOpen, actInfo}, about: "Show run details"},
		{ctx: ctxMain, actions: []keyAction{actResume}, about: "Resume parked run in kept worktree"},
		{ctx: ctxMain, actions: []keyAction{actClose}, about: "Clean up a past run's worktree"},
		{ctx: ctxMain, actions: []keyAction{actToggleFilter}, about: "Filter this project or all projects"},
	}

	detailSpecs := []helpRowSpec{
		{ctx: ctxDetail, actions: []keyAction{actBack}, about: "Go back"},
		{ctx: ctxDetail, actions: []keyAction{actScrollDown, actScrollUp}, about: "Scroll down / up"},
		{ctx: ctxDetail, actions: []keyAction{actPageDown, actPageUp}, about: "Page down / up"},
		{ctx: ctxDetail, actions: []keyAction{actScrollTop, actScrollBottom}, about: "Scroll to top / bottom"},
		{ctx: ctxDetail, actions: []keyAction{actOpen}, about: "Run: do what the agent waits for"},
		{ctx: ctxDetail, actions: []keyAction{actJumpToBlock}, about: "Run: jump to Rex block"},
		{ctx: ctxDetail, actions: []keyAction{actSuspend}, about: "Run: suspend (keep worktree)"},
		{ctx: ctxDetail, actions: []keyAction{actResume}, about: "Run: resume"},
		{ctx: ctxDetail, actions: []keyAction{actClose}, about: "Run: close & clean up worktree"},
		{ctx: ctxDetail, actions: []keyAction{actToggleDebug}, about: "Run: toggle debug details"},
		{ctx: ctxDetail, actions: []keyAction{actCopyError}, about: "Run: copy the error"},
		{ctx: ctxDetail, actions: []keyAction{actDispatch}, about: "Issue: dispatch"},
		{ctx: ctxDetail, actions: []keyAction{actOpenBrowser}, about: "Issue: open URL in browser"},
		{ctx: ctxDetail, actions: []keyAction{actSettings}, about: "Open settings"},
	}

	modalSpecs := []helpRowSpec{
		{literal: "Enter", about: "Confirm, toggle, or dispatch"},
		{literal: "Esc", about: "Go back, cancel, or close overlay"},
		{literal: "x", about: "Cancel dispatch wizard (non-text steps) or confirm clear"},
		{literal: "r", about: "Retry failed schema, scope, or host discovery"},
		{literal: "q / e", about: "Switch section tabs or step"},
		{literal: "J / K", about: "Scroll issue context (dispatch)"},
		{literal: "o / y / O", about: "OAuth URL: generate / copy / open (Linear)"},
	}

	notes := func(width int) []string {
		return []string{
			st.overlayMuted.Render(truncateText(" override keys in ~/.dispatch/keys.toml", width)),
			st.overlayMuted.Render(truncateText(" in [keys.main] [keys.detail] [keys.inbox]", width)),
			st.overlayMuted.Render(truncateText(" set an action to \"no_op\" to unbind it", width)),
			st.overlayMuted.Render(truncateText(" needs a terminal of at least 60x14", width)),
			st.overlayMuted.Render(truncateText(" sidebar ● marks another project with waiting runs", width)),
		}
	}

	boxWidth := overlayWidthWide
	if maxWidth >= 120 {
		boxWidth = 114
	}
	boxWidth, innerWidth := resolveOverlayWidths(boxWidth, maxWidth)

	var body []string
	if innerWidth >= 96 {
		colWidth := (innerWidth - 3) / 2
		rightWidth := innerWidth - colWidth - 3

		left := renderHelpSection(st, km, "workspace", workspaceSpecs, keyCol, colWidth)
		left = append(left, "")
		left = append(left, renderHelpSection(st, km, "agents", agentsSpecs, keyCol, colWidth)...)
		left = append(left, "")
		left = append(left, renderHelpSection(st, km, "needs you", inboxSpecs, keyCol, colWidth)...)
		left = append(left, "")
		left = append(left, renderHelpSection(st, km, "issues", issuesSpecs, keyCol, colWidth)...)

		right := renderHelpSection(st, km, "history", historySpecs, keyCol, rightWidth)
		right = append(right, "")
		right = append(right, renderHelpSection(st, km, "detail views", detailSpecs, keyCol, rightWidth)...)
		right = append(right, "")
		right = append(right, renderHelpSection(st, km, "modals & dispatch", modalSpecs, keyCol, rightWidth)...)
		right = append(right, "")
		right = append(right, notes(rightWidth)...)

		rowsCount := maxInt(len(left), len(right))
		for i := 0; i < rowsCount; i++ {
			l := ""
			if i < len(left) {
				l = left[i]
			}
			r := ""
			if i < len(right) {
				r = right[i]
			}
			body = append(body, overlayPadLine(st, l, colWidth)+st.overlayLine.Render(" │ ")+overlayPadLine(st, r, rightWidth))
		}
	} else {
		body = append(body, renderHelpSection(st, km, "workspace", workspaceSpecs, keyCol, innerWidth)...)
		body = append(body, "")
		body = append(body, renderHelpSection(st, km, "agents", agentsSpecs, keyCol, innerWidth)...)
		body = append(body, "")
		body = append(body, renderHelpSection(st, km, "needs you", inboxSpecs, keyCol, innerWidth)...)
		body = append(body, "")
		body = append(body, renderHelpSection(st, km, "issues", issuesSpecs, keyCol, innerWidth)...)
		body = append(body, "")
		body = append(body, renderHelpSection(st, km, "history", historySpecs, keyCol, innerWidth)...)
		body = append(body, "")
		body = append(body, renderHelpSection(st, km, "detail views", detailSpecs, keyCol, innerWidth)...)
		body = append(body, "")
		body = append(body, renderHelpSection(st, km, "modals & dispatch", modalSpecs, keyCol, innerWidth)...)
		body = append(body, "")
		body = append(body, notes(innerWidth)...)
	}

	hint := "esc or ? to close"
	maxBody := maxInt(4, maxHeight-8)
	if len(body) > maxBody {
		*scroll = maxInt(0, minInt(*scroll, len(body)-maxBody))
		hint = fmt.Sprintf("↕ j/k scroll · %d-%d of %d · esc or ? to close", *scroll+1, *scroll+maxBody, len(body))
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
	case key == "pgdown" || key == "ctrl+d":
		m.helpScroll += helpPageRows
	case key == "pgup" || key == "ctrl+u":
		m.helpScroll -= helpPageRows
	}
}
