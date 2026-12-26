package tui

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

type keyContext string

const (
	ctxMain   keyContext = "main"
	ctxDetail keyContext = "detail"
	ctxInbox  keyContext = "inbox"
)

type keyAction string

const (
	actNoOp         keyAction = "no_op"
	actQuit         keyAction = "quit"
	actHelp         keyAction = "help"
	actRefresh      keyAction = "refresh"
	actSettings     keyAction = "settings"
	actAddHost      keyAction = "add_host"
	actPrevTab      keyAction = "prev_tab"
	actNextTab      keyAction = "next_tab"
	actMoveDown     keyAction = "move_down"
	actMoveUp       keyAction = "move_up"
	actTop          keyAction = "top"
	actBottom       keyAction = "bottom"
	actOpen         keyAction = "open"
	actSelectIssue  keyAction = "select_issue"
	actCreateIssue  keyAction = "create_issue"
	actExploreIssue keyAction = "explore_issue"
	actOpenBrowser  keyAction = "open_browser"
	actInfo         keyAction = "info"
	actDispatch     keyAction = "dispatch"
	actNewAgent     keyAction = "new_agent"
	actJumpToBlock  keyAction = "jump_to_block"
	actSuspend      keyAction = "suspend"
	actResume       keyAction = "resume"
	actProxy        keyAction = "proxy"
	actStartReview  keyAction = "start_review"
	actClose        keyAction = "close"
	actPrune        keyAction = "prune"
	actToggleFilter keyAction = "toggle_filter"
	actToggleDebug  keyAction = "toggle_debug"
	actBack         keyAction = "back"
	actFocusList    keyAction = "focus_list"
	actScrollDown   keyAction = "scroll_down"
	actScrollUp     keyAction = "scroll_up"
	actPageDown     keyAction = "page_down"
	actPageUp       keyAction = "page_up"
	actScrollTop    keyAction = "scroll_top"
	actScrollBottom keyAction = "scroll_bottom"
	actMessages     keyAction = "messages"
	actInbox        keyAction = "inbox"
	actFocusInbox   keyAction = "focus_inbox"
	actApprove      keyAction = "approve"
	actDeny         keyAction = "deny"
	actCopyError    keyAction = "copy_error"
)

type keyBindingDoc struct {
	action keyAction
	about  string
}

var keyBindingDocs = map[keyContext][]keyBindingDoc{
	ctxMain: {
		{actBack, "Go back"},
		{actFocusList, "Move focus into the main pane"},
		{actPrevTab, "Previous tab (Agents, Issues, History)"},
		{actNextTab, "Next tab (Agents, Issues, History)"},
		{actMoveDown, "Move down"},
		{actMoveUp, "Move up"},
		{actTop, "Jump to the top"},
		{actBottom, "Jump to the bottom"},
		{actOpen, "Open selection"},
		{actSelectIssue, "Toggle issue selection for multi-issue dispatch"},
		{actCreateIssue, "Create a new issue in a configured source (drafts auto-save)"},
		{actExploreIssue, "Explore the selected issue in the full workspace"},
		{actOpenBrowser, "Open the original GitHub or Linear issue in your browser"},
		{actInfo, "Show details of the selection"},
		{actDispatch, "Dispatch the selected issue"},
		{actNewAgent, "Start an agent without an issue (creates a dispatch issue)"},
		{actJumpToBlock, "Jump to the agent's Rex block"},
		{actSuspend, "Suspend an active run and keep its worktree"},
		{actResume, "Resume a parked run in its kept worktree"},
		{actProxy, "Open a remote run's board or server locally"},
		{actStartReview, "Open the no-mistakes review pipeline in a split Rex block"},
		{actClose, "Close a run and clean up its worktree, or close a dispatch issue"},
		{actPrune, "Prune old runs, stale worktrees, pools, and logs"},
		{actToggleFilter, "Show agents for this project or all projects"},
		{actRefresh, "Refresh issues, hosts and daemon state"},
		{actSettings, "Settings (project sources, harnesses, tools, connectors, workflow, about)"},
		{actAddHost, "Add a host"},
		{actInbox, "Jump to the current project's agents that need you"},
		{actFocusInbox, "Move focus to the current project's needs-you inbox"},
		{actMessages, "Open this session's message log"},
		{actHelp, "Show key bindings"},
		{actQuit, "Quit"},
	},
	ctxDetail: {
		{actBack, "Go back"},
		{actScrollDown, "Scroll down"},
		{actScrollUp, "Scroll up"},
		{actPageDown, "Page down"},
		{actPageUp, "Page up"},
		{actScrollTop, "Scroll to the top"},
		{actScrollBottom, "Scroll to the bottom"},
		{actJumpToBlock, "Run view: jump to the agent's Rex block"},
		{actStartReview, "Run view: open no-mistakes review in a split Rex block"},
		{actSuspend, "Run view: suspend and keep worktree"},
		{actResume, "Run view: resume"},
		{actClose, "Run view: close or clean up worktree"},
		{actToggleDebug, "Run view: toggle debug details"},
		{actDispatch, "Issue view: dispatch this issue"},
		{actOpenBrowser, "Issue view: open original GitHub or Linear URL in browser"},
		{actOpen, "Run view: do what the agent is waiting for"},
		{actCopyError, "Run view: copy the error"},
		{actMessages, "Open this session's message log"},
		{actSettings, "Open settings"},
	},
	ctxInbox: {
		{actBack, "Back to the agent list"},
		{actMoveDown, "Next card"},
		{actMoveUp, "Previous card"},
		{actScrollDown, "Scroll a long prompt down"},
		{actScrollUp, "Scroll a long prompt up"},
		{actPageDown, "Page a long prompt down"},
		{actPageUp, "Page a long prompt up"},
		{actApprove, "Approve the permission prompt or the design"},
		{actDeny, "Deny the permission prompt"},
		{actOpen, "Open the board or review, or jump to the agent"},
		{actJumpToBlock, "Jump to the agent's Rex block"},
		{actInfo, "Show run details"},
		{actResume, "Resume a stopped run"},
		{actClose, "Close a run and clean up its worktree"},
	},
}

var defaultKeyBindings = map[keyContext]map[string]keyAction{
	ctxMain: {
		"esc": actBack, "h": actBack, "left": actBack,
		"l": actFocusList, "right": actFocusList,
		"q": actPrevTab,
		"e": actNextTab,
		"j": actMoveDown, "down": actMoveDown,
		"k": actMoveUp, "up": actMoveUp,
		"g":      actTop,
		"G":      actBottom,
		"enter":  actOpen,
		"space":  actSelectIssue,
		"N":      actCreateIssue,
		"I":      actExploreIssue,
		"o":      actOpenBrowser,
		"i":      actInfo,
		"d":      actDispatch,
		"c":      actNewAgent,
		"b":      actJumpToBlock,
		"s":      actSuspend,
		"u":      actResume,
		"p":      actProxy,
		"R":      actStartReview,
		"x":      actClose,
		"P":      actPrune,
		"f":      actToggleFilter,
		"r":      actRefresh,
		",":      actSettings,
		"n":      actAddHost,
		"!":      actInbox,
		"tab":    actFocusInbox,
		"m":      actMessages,
		"?":      actHelp,
		"ctrl+c": actQuit,
	},
	ctxDetail: {
		"esc": actBack,
		"j":   actScrollDown, "down": actScrollDown,
		"k": actScrollUp, "up": actScrollUp,
		"pgdown": actPageDown, "ctrl+d": actPageDown,
		"pgup": actPageUp, "ctrl+u": actPageUp,
		"g": actScrollTop,
		"G": actScrollBottom,
		"b": actJumpToBlock, "f": actJumpToBlock,
		"R":     actStartReview,
		"s":     actSuspend,
		"u":     actResume,
		"x":     actClose,
		"v":     actToggleDebug,
		"d":     actDispatch,
		"o":     actOpenBrowser,
		",":     actSettings,
		"enter": actOpen,
		"y":     actCopyError,
		"m":     actMessages,
	},
	ctxInbox: {
		"tab": actBack, "esc": actBack, "h": actBack, "left": actBack,
		"j": actMoveDown, "down": actMoveDown,
		"k": actMoveUp, "up": actMoveUp,
		"J": actScrollDown, "K": actScrollUp,
		"pgdown": actPageDown, "ctrl+d": actPageDown,
		"pgup": actPageUp, "ctrl+u": actPageUp,
		"a": actApprove, "n": actDeny,
		"enter": actOpen, "b": actJumpToBlock,
		"i": actInfo, "u": actResume, "x": actClose,
	},
}

type keyMap struct {
	bindings map[keyContext]map[string]keyAction
}

func defaultKeyMap() keyMap {
	km := keyMap{bindings: make(map[keyContext]map[string]keyAction, len(defaultKeyBindings))}
	for ctx, binds := range defaultKeyBindings {
		km.bindings[ctx] = make(map[string]keyAction, len(binds))
		for k, a := range binds {
			km.bindings[ctx][k] = a
		}
	}
	return km
}

type keysFile struct {
	Keys map[string]map[string]string `toml:"keys"`
}

func loadKeyMap(path string) (keyMap, []string) {
	km := defaultKeyMap()
	var file keysFile
	md, err := toml.DecodeFile(path, &file)
	if errors.Is(err, os.ErrNotExist) {
		return km, nil
	}
	if err != nil {
		return km, []string{fmt.Sprintf("%s: %v (using default key bindings)", path, err)}
	}
	var warnings []string
	for _, k := range md.Undecoded() {
		warnings = append(warnings, fmt.Sprintf("%s: unknown setting %q", path, k.String()))
	}
	for ctxName, binds := range file.Keys {
		ctx := keyContext(ctxName)
		known, ok := km.bindings[ctx]
		if !ok {
			warnings = append(warnings, fmt.Sprintf("%s: unknown section [keys.%s] (use [keys.main], [keys.detail] or [keys.inbox])", path, ctxName))
			continue
		}
		for key, actionName := range binds {
			action := keyAction(strings.TrimSpace(actionName))
			if action == "cancel_or_cleanup" {
				action = actClose
			}
			if action == actNoOp {
				delete(known, key)
				continue
			}
			if !actionAllowed(ctx, action) {
				warnings = append(warnings, fmt.Sprintf("%s: unknown action %q for %q in [keys.%s]", path, actionName, key, ctxName))
				continue
			}
			known[key] = action
		}
	}
	sort.Strings(warnings)
	return km, warnings
}

func actionAllowed(ctx keyContext, action keyAction) bool {
	for _, doc := range keyBindingDocs[ctx] {
		if doc.action == action {
			return true
		}
	}
	return false
}

func (k keyMap) action(ctx keyContext, key string) keyAction {
	if act, ok := k.bindings[ctx][key]; ok {
		return act
	}
	if key == " " {
		return k.bindings[ctx]["space"]
	}
	return ""
}

func (k keyMap) keysFor(ctx keyContext, action keyAction) []string {
	var keys []string
	for key, a := range k.bindings[ctx] {
		if a == action {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if ri, rj := keyRank(keys[i]), keyRank(keys[j]); ri != rj {
			return ri < rj
		}
		return keys[i] < keys[j]
	})
	return keys
}

func keyRank(key string) int {
	switch {
	case key == "esc" || key == "tab":
		return 0
	case len(key) == 1 && (key[0] >= 'a' && key[0] <= 'z' || key[0] >= 'A' && key[0] <= 'Z' || key[0] >= '0' && key[0] <= '9'):
		return 1
	case len(key) == 1:
		return 2
	case strings.Contains(key, "+"):
		return 4
	default:
		return 3
	}
}

func (k keyMap) helpKeysFor(ctx keyContext, action keyAction) []string {
	keys := k.keysFor(ctx, action)
	if len(keys) <= 1 {
		return keys
	}
	present := make(map[string]bool, len(keys))
	for _, key := range keys {
		present[key] = true
	}
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		switch key {
		case "left":
			if present["h"] {
				continue
			}
		case "down":
			if present["j"] {
				continue
			}
		case "up":
			if present["k"] {
				continue
			}
		case "right":
			if present["l"] {
				continue
			}
		}
		out = append(out, key)
	}
	return out
}

func (k keyMap) hint(ctx keyContext, action keyAction, label string) string {
	keys := k.keysFor(ctx, action)
	if len(keys) == 0 {
		return ""
	}
	return displayKey(keys[0]) + " " + label
}

func (k keyMap) pairHint(ctx keyContext, first, second keyAction, label string) string {
	k1 := k.keysFor(ctx, first)
	k2 := k.keysFor(ctx, second)
	switch {
	case len(k1) > 0 && len(k2) > 0:
		return displayKey(k1[0]) + "/" + displayKey(k2[0]) + " " + label
	case len(k1) > 0:
		return displayKey(k1[0]) + " " + label
	case len(k2) > 0:
		return displayKey(k2[0]) + " " + label
	default:
		return ""
	}
}

func displayKey(key string) string {
	switch key {
	case "esc":
		return "Esc"
	case "enter":
		return "Enter"
	case "tab":
		return "Tab"
	case "shift+tab":
		return "Shift+Tab"
	case "space":
		return "Space"
	case "I":
		return "Shift+I"
	case "N":
		return "Shift+N"
	case "P":
		return "Shift+P"
	case "ctrl+c":
		return "Ctrl+C"
	case "ctrl+d":
		return "Ctrl+D"
	case "ctrl+u":
		return "Ctrl+U"
	case "pgdown":
		return "PgDn"
	case "pgup":
		return "PgUp"
	}
	return key
}

func joinHints(hints ...string) string {
	out := make([]string, 0, len(hints))
	for _, h := range hints {
		if h != "" {
			out = append(out, h)
		}
	}
	return strings.Join(out, " · ")
}
