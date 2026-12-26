package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Kareeme246/dispatch/internal/config"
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

var helpWorkspaceSpecs = []helpRowSpec{
	{ctx: ctxMain, actions: []keyAction{actBack}, about: "Go back"},
	{ctx: ctxMain, actions: []keyAction{actMoveDown, actMoveUp}, about: "Move down / up"},
	{ctx: ctxMain, actions: []keyAction{actTop, actBottom}, about: "Jump to top / bottom"},
	{ctx: ctxMain, actions: []keyAction{actFocusList}, about: "Move focus into main pane"},
	{ctx: ctxMain, actions: []keyAction{actPrevTab, actNextTab}, about: "Previous / next tab"},
	{ctx: ctxMain, actions: []keyAction{actOpen}, about: "Open selection"},
	{ctx: ctxMain, actions: []keyAction{actInfo}, about: "Show details of selection"},
	{ctx: ctxMain, actions: []keyAction{actPrune}, about: "Prune old runs, stale worktrees, pools, and logs"},
	{ctx: ctxMain, actions: []keyAction{actRefresh}, about: "Refresh issues, hosts and daemon"},
	{ctx: ctxMain, actions: []keyAction{actSettings}, about: "Settings"},
	{ctx: ctxMain, actions: []keyAction{actAddHost}, about: "Add a host"},
	{ctx: ctxMain, actions: []keyAction{actMessages}, about: "Message log"},
	{ctx: ctxMain, actions: []keyAction{actHelp}, about: "Show key bindings"},
	{ctx: ctxMain, actions: []keyAction{actQuit}, about: "Quit"},
}

var helpAgentsSpecs = []helpRowSpec{
	{ctx: ctxMain, actions: []keyAction{actOpen}, about: "Jump to agent or inspect run"},
	{ctx: ctxMain, actions: []keyAction{actNewAgent}, about: "Start an agent without an issue"},
	{ctx: ctxMain, actions: []keyAction{actJumpToBlock}, about: "Jump to the agent's Rex block"},
	{ctx: ctxMain, actions: []keyAction{actSuspend}, about: "Suspend active run (keep worktree)"},
	{ctx: ctxMain, actions: []keyAction{actResume}, about: "Resume parked run in kept worktree"},
	{ctx: ctxMain, actions: []keyAction{actClose}, about: "Close run & clean up worktree"},
	{ctx: ctxMain, actions: []keyAction{actStartReview}, about: "Open no-mistakes review in a split Rex block"},
	{ctx: ctxMain, actions: []keyAction{actProxy}, about: "Open remote run's board or server"},
	{ctx: ctxMain, actions: []keyAction{actToggleFilter}, about: "Filter this project or all projects"},
	{ctx: ctxMain, actions: []keyAction{actInfo}, about: "Show run details"},
}

var helpInboxSpecs = []helpRowSpec{
	{ctx: ctxMain, actions: []keyAction{actInbox, actFocusInbox}, about: "Current project's needs-you inbox"},
	{literal: "1-9", about: "Select a card"},
	{ctx: ctxInbox, actions: []keyAction{actBack}, about: "Back to the agent list"},
	{ctx: ctxInbox, actions: []keyAction{actMoveDown, actMoveUp}, about: "Next / previous card"},
	{ctx: ctxInbox, actions: []keyAction{actScrollDown, actScrollUp}, about: "Scroll a long prompt"},
	{ctx: ctxInbox, actions: []keyAction{actPageDown, actPageUp}, about: "Page a long prompt"},
	{ctx: ctxInbox, actions: []keyAction{actApprove, actDeny}, about: "Approve / deny the prompt shown"},
	{ctx: ctxInbox, actions: []keyAction{actOpen}, about: "Open board or review, or jump"},
	{ctx: ctxInbox, actions: []keyAction{actJumpToBlock}, about: "Jump to the agent's Rex block"},
	{ctx: ctxInbox, actions: []keyAction{actInfo}, about: "Show run details"},
	{ctx: ctxInbox, actions: []keyAction{actResume}, about: "Resume a stopped run"},
	{ctx: ctxInbox, actions: []keyAction{actClose}, about: "Close a run and clean up its worktree"},
}

var helpIssuesSpecs = []helpRowSpec{
	{ctx: ctxMain, actions: []keyAction{actSelectIssue}, about: "Toggle issue for multi-issue dispatch"},
	{ctx: ctxMain, actions: []keyAction{actOpen, actDispatch}, about: "Dispatch selected issue(s)"},
	{ctx: ctxMain, actions: []keyAction{actCreateIssue}, about: "Create a new issue"},
	{ctx: ctxMain, actions: []keyAction{actNewAgent}, about: "Start an agent without an issue"},
	{ctx: ctxMain, actions: []keyAction{actClose}, about: "Close a dispatch issue"},
	{ctx: ctxMain, actions: []keyAction{actExploreIssue}, about: "Explore issue in full workspace"},
	{ctx: ctxMain, actions: []keyAction{actOpenBrowser}, about: "Open original issue in browser"},
	{ctx: ctxMain, actions: []keyAction{actInfo}, about: "Show issue details"},
}

var helpHistorySpecs = []helpRowSpec{
	{ctx: ctxMain, actions: []keyAction{actOpen, actInfo}, about: "Show run details"},
	{ctx: ctxMain, actions: []keyAction{actResume}, about: "Resume parked run in kept worktree"},
	{ctx: ctxMain, actions: []keyAction{actClose}, about: "Clean up a past run's worktree"},
	{ctx: ctxMain, actions: []keyAction{actToggleFilter}, about: "Filter this project or all projects"},
}

var helpDetailSpecs = []helpRowSpec{
	{ctx: ctxDetail, actions: []keyAction{actBack}, about: "Go back"},
	{ctx: ctxDetail, actions: []keyAction{actScrollDown, actScrollUp}, about: "Scroll down / up"},
	{ctx: ctxDetail, actions: []keyAction{actPageDown, actPageUp}, about: "Page down / up"},
	{ctx: ctxDetail, actions: []keyAction{actScrollTop, actScrollBottom}, about: "Scroll to top / bottom"},
	{ctx: ctxDetail, actions: []keyAction{actOpen}, about: "Run: do what the agent waits for"},
	{ctx: ctxDetail, actions: []keyAction{actJumpToBlock}, about: "Run: jump to Rex block"},
	{ctx: ctxDetail, actions: []keyAction{actSuspend}, about: "Run: suspend (keep worktree)"},
	{ctx: ctxDetail, actions: []keyAction{actResume}, about: "Run: resume"},
	{ctx: ctxDetail, actions: []keyAction{actStartReview}, about: "Run: open no-mistakes review in a split Rex block"},
	{ctx: ctxDetail, actions: []keyAction{actClose}, about: "Run: close & clean up worktree"},
	{ctx: ctxDetail, actions: []keyAction{actToggleDebug}, about: "Run: toggle debug details"},
	{ctx: ctxDetail, actions: []keyAction{actCopyError}, about: "Run: copy the error"},
	{ctx: ctxDetail, actions: []keyAction{actDispatch}, about: "Issue: dispatch"},
	{ctx: ctxDetail, actions: []keyAction{actOpenBrowser}, about: "Issue: open URL in browser"},
	{ctx: ctxDetail, actions: []keyAction{actMessages}, about: "Open this session's message log"},
	{ctx: ctxDetail, actions: []keyAction{actSettings}, about: "Open settings"},
}

var helpModalSpecs = []helpRowSpec{
	{literal: "Enter", about: "Confirm, toggle, or dispatch"},
	{literal: "Esc", about: "Go back, cancel, or close overlay"},
	{literal: "x", about: "Cancel dispatch wizard (non-text steps) or confirm clear"},
	{literal: "r", about: "Retry failed schema, scope, or host discovery"},
	{literal: "q / e", about: "Switch section tabs or step"},
	{literal: "j / k", about: "Move in modal lists"},
	{literal: "J / K", about: "Scroll issue context (dispatch)"},
	{literal: "o", about: "Open issue URL (dispatch)"},
	{literal: "o / y / O", about: "OAuth URL: generate / copy / open (Linear)"},
	{literal: "Tab", about: "Next form field"},
	{literal: "Ctrl+S", about: "Create issue in the issue editor"},
}

func allHelpRowSpecs() []helpRowSpec {
	var out []helpRowSpec
	for _, specs := range [][]helpRowSpec{
		helpWorkspaceSpecs, helpAgentsSpecs, helpInboxSpecs, helpIssuesSpecs,
		helpHistorySpecs, helpDetailSpecs, helpModalSpecs,
	} {
		out = append(out, specs...)
	}
	return out
}

func renderHelpOverlay(st styles, km keyMap, keysPath string, maxWidth int, maxHeight int, scroll *int) string {
	const keyCol = 15

	workspaceSpecs := helpWorkspaceSpecs
	agentsSpecs := helpAgentsSpecs
	inboxSpecs := helpInboxSpecs
	issuesSpecs := helpIssuesSpecs
	historySpecs := helpHistorySpecs
	detailSpecs := helpDetailSpecs
	modalSpecs := helpModalSpecs

	keysDir := shortenHome(filepath.Dir(keysPath))
	notes := func(width int) []string {
		return []string{
			st.overlayMuted.Render(truncateText(" modal keys are fixed; keymap overrides apply to workspace, detail and inbox", width)),
			st.overlayMuted.Render(truncateText(" override "+filepath.Base(keysPath)+" in "+keysDir, width)),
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

		right := notes(rightWidth)
		right = append(right, "")
		right = append(right, renderHelpSection(st, km, "history", historySpecs, keyCol, rightWidth)...)
		right = append(right, "")
		right = append(right, renderHelpSection(st, km, "detail views", detailSpecs, keyCol, rightWidth)...)
		right = append(right, "")
		right = append(right, renderHelpSection(st, km, "modals & dispatch", modalSpecs, keyCol, rightWidth)...)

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
		body = append(body, notes(innerWidth)...)
		body = append(body, "")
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
	}

	firstKey := func(ctx keyContext, action keyAction, fallback string) string {
		if keys := km.keysFor(ctx, action); len(keys) > 0 {
			return displayKey(keys[0])
		}
		return fallback
	}
	closeKey := firstKey(ctxMain, actBack, "esc")
	helpKey := firstKey(ctxMain, actHelp, "?")
	closeHint := strings.ToLower(closeKey) + " or " + helpKey + " to close"
	downKey := firstKey(ctxMain, actMoveDown, "j")
	upKey := firstKey(ctxMain, actMoveUp, "k")
	hint := closeHint
	maxBody := maxInt(4, maxHeight-8)
	if len(body) > maxBody {
		*scroll = maxInt(0, minInt(*scroll, len(body)-maxBody))
		hint = fmt.Sprintf("↕ %s/%s scroll · %d-%d of %d · %s", downKey, upKey, *scroll+1, *scroll+maxBody, len(body), closeHint)
		body = body[*scroll : *scroll+maxBody]
	} else {
		*scroll = 0
	}

	return renderOverlayFrame(st, overlaySpec{
		title:        "key bindings",
		body:         body,
		hint:         hint,
		cancelLabel:  " " + strings.ToLower(closeKey) + " close ",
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
