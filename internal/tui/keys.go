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
)

type keyAction string

const (
	actNoOp            keyAction = "no_op"
	actQuit            keyAction = "quit"
	actHelp            keyAction = "help"
	actRefresh         keyAction = "refresh"
	actSettings        keyAction = "settings"
	actProjectSources  keyAction = "project_sources"
	actAddHost         keyAction = "add_host"
	actPrevTab         keyAction = "prev_tab"
	actNextTab         keyAction = "next_tab"
	actMoveDown        keyAction = "move_down"
	actMoveUp          keyAction = "move_up"
	actTop             keyAction = "top"
	actBottom          keyAction = "bottom"
	actOpen            keyAction = "open"
	actInfo            keyAction = "info"
	actDispatch        keyAction = "dispatch"
	actJumpToBlock     keyAction = "jump_to_block"
	actResume          keyAction = "resume"
	actProxy           keyAction = "proxy"
	actCancelOrCleanup keyAction = "cancel_or_cleanup"
	actToggleFilter    keyAction = "toggle_filter"
	actBack            keyAction = "back"
	actFocusList       keyAction = "focus_list"
	actScrollDown      keyAction = "scroll_down"
	actScrollUp        keyAction = "scroll_up"
	actPageDown        keyAction = "page_down"
	actPageUp          keyAction = "page_up"
	actScrollTop       keyAction = "scroll_top"
	actScrollBottom    keyAction = "scroll_bottom"
)

type keyBindingDoc struct {
	action keyAction
	about  string
}

var keyBindingDocs = map[keyContext][]keyBindingDoc{
	ctxMain: {
		{actBack, "Back up to Projects; from Projects, show every project's agents"},
		{actFocusList, "With no project selected, move from Projects into the agent list"},
		{actPrevTab, "Previous tab (Agents, Issues, History)"},
		{actNextTab, "Next tab (Agents, Issues, History)"},
		{actMoveDown, "Move down"},
		{actMoveUp, "Move up"},
		{actTop, "Jump to the top"},
		{actBottom, "Jump to the bottom"},
		{actOpen, "Open the selection (enter a project, add project/host, jump to agent, show issue)"},
		{actInfo, "Show details of the selection"},
		{actDispatch, "Dispatch the selected issue"},
		{actJumpToBlock, "Jump to the agent's Rex block"},
		{actResume, "Resume a parked run in its kept worktree"},
		{actProxy, "Open a remote run's board or server locally"},
		{actCancelOrCleanup, "Cancel a live run, or clean up a parked or past run's worktree"},
		{actToggleFilter, "Show agents for this project or all projects"},
		{actRefresh, "Refresh issues, hosts and daemon state"},
		{actSettings, "Settings"},
		{actProjectSources, "Configure issue sources (GitHub, Linear, connectors) for the selected project"},
		{actAddHost, "Add a host"},
		{actHelp, "Show key bindings"},
		{actQuit, "Quit"},
	},
	ctxDetail: {
		{actBack, "Back to the list"},
		{actScrollDown, "Scroll down"},
		{actScrollUp, "Scroll up"},
		{actPageDown, "Page down"},
		{actPageUp, "Page up"},
		{actScrollTop, "Scroll to the top"},
		{actScrollBottom, "Scroll to the bottom"},
		{actJumpToBlock, "Run view: jump to the agent's Rex block"},
		{actResume, "Run view: resume"},
		{actCancelOrCleanup, "Run view: cancel or clean up"},
		{actDispatch, "Issue view: dispatch this issue"},
		{actProjectSources, "Project info: configure issue sources"},
	},
}

var defaultKeyBindings = map[keyContext]map[string]keyAction{
	ctxMain: {
		"esc": actBack,
		"l":   actFocusList, "right": actFocusList, "tab": actFocusList,
		"q": actPrevTab, "[": actPrevTab,
		"e": actNextTab, "]": actNextTab,
		"j": actMoveDown, "down": actMoveDown,
		"k": actMoveUp, "up": actMoveUp,
		"g":     actTop,
		"G":     actBottom,
		"enter": actOpen,
		"i":     actInfo,
		"d":     actDispatch,
		"b":     actJumpToBlock,
		"R":     actResume,
		"p":     actProxy,
		"x":     actCancelOrCleanup,
		"f":     actToggleFilter,
		"r":     actRefresh,
		"s":     actSettings,
		"S":     actProjectSources,
		"H":     actAddHost,
		"?":     actHelp,
		"Q":     actQuit,
	},
	ctxDetail: {
		"esc": actBack, "q": actBack, "enter": actBack,
		"j": actScrollDown, "down": actScrollDown,
		"k": actScrollUp, "up": actScrollUp,
		"pgdown": actPageDown, "ctrl+d": actPageDown,
		"pgup": actPageUp, "ctrl+u": actPageUp,
		"g": actScrollTop,
		"G": actScrollBottom,
		"b": actJumpToBlock, "f": actJumpToBlock,
		"R": actResume,
		"x": actCancelOrCleanup,
		"d": actDispatch,
		"S": actProjectSources,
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
			warnings = append(warnings, fmt.Sprintf("%s: unknown section [keys.%s] (use [keys.main] or [keys.detail])", path, ctxName))
			continue
		}
		for key, actionName := range binds {
			action := keyAction(strings.TrimSpace(actionName))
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
	return k.bindings[ctx][key]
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
	case key == "esc":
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

func (k keyMap) hint(ctx keyContext, action keyAction, label string) string {
	keys := k.keysFor(ctx, action)
	if len(keys) == 0 {
		return ""
	}
	return displayKey(keys[0]) + " " + label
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
