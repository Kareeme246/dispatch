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
	ctxWizard keyContext = "wizard"
)

type keyAction string

const (
	actNoOp                 keyAction = "no_op"
	actQuit                 keyAction = "quit"
	actHelp                 keyAction = "help"
	actRefresh              keyAction = "refresh"
	actSettings             keyAction = "settings"
	actAddHost              keyAction = "add_host"
	actPrevTab              keyAction = "prev_tab"
	actNextTab              keyAction = "next_tab"
	actMoveDown             keyAction = "move_down"
	actMoveUp               keyAction = "move_up"
	actTop                  keyAction = "top"
	actBottom               keyAction = "bottom"
	actOpen                 keyAction = "open"
	actSelectIssue          keyAction = "select_issue"
	actCreateIssue          keyAction = "create_issue"
	actExploreIssue         keyAction = "explore_issue"
	actOpenBrowser          keyAction = "open_browser"
	actInfo                 keyAction = "info"
	actDispatch             keyAction = "dispatch"
	actNewAgent             keyAction = "new_agent"
	actJumpToBlock          keyAction = "jump_to_block"
	actSendMessage          keyAction = "send_message"
	actSuspend              keyAction = "suspend"
	actResume               keyAction = "resume"
	actProxy                keyAction = "proxy"
	actStartReview          keyAction = "start_review"
	actClose                keyAction = "close"
	actPrune                keyAction = "prune"
	actToggleDebug          keyAction = "toggle_debug"
	actBack                 keyAction = "back"
	actFocusList            keyAction = "focus_list"
	actScrollDown           keyAction = "scroll_down"
	actScrollUp             keyAction = "scroll_up"
	actPageDown             keyAction = "page_down"
	actPageUp               keyAction = "page_up"
	actScrollTop            keyAction = "scroll_top"
	actScrollBottom         keyAction = "scroll_bottom"
	actMessages             keyAction = "messages"
	actInbox                keyAction = "inbox"
	actFocusInbox           keyAction = "focus_inbox"
	actApprove              keyAction = "approve"
	actDeny                 keyAction = "deny"
	actCopyError            keyAction = "copy_error"
	actPalette              keyAction = "palette"
	actAddProject           keyAction = "add_project"
	actWizardSetDefault     keyAction = "wizard_set_default"
	actWizardFinishDefaults keyAction = "wizard_finish_defaults"
	actUpdateDispatch       keyAction = "update_dispatch"
)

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
		"w":      actSendMessage,
		"s":      actSuspend,
		"u":      actResume,
		"p":      actProxy,
		"R":      actStartReview,
		"x":      actClose,
		"P":      actPrune,
		"r":      actRefresh,
		"U":      actUpdateDispatch,
		",":      actSettings,
		"n":      actAddHost,
		"A":      actAddProject,
		":":      actPalette,
		"ctrl+p": actPalette,
		"!":      actInbox,
		"tab":    actFocusInbox,
		"t":      actTrace,
		"m":      actMessages,
		"?":      actHelp,
		"ctrl+c": actQuit,
	},
	ctxTrace: {
		"t": actTrace,
		"j": actMoveDown, "down": actMoveDown,
		"k": actMoveUp, "up": actMoveUp,
		"g": actTop, "G": actBottom,
		"h": actTraceEarlier, "left": actTraceEarlier,
		"l": actTraceLater, "right": actTraceLater,
		"+": actTraceCloser, "=": actTraceCloser, "-": actTraceWider,
		"tab": actTraceGroup, "enter": actOpen, "i": actInfo,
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
		"w":     actSendMessage,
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
		":":     actPalette, "ctrl+p": actPalette,
	},
	ctxInbox: {
		"tab": actBack, "esc": actBack, "h": actBack, "left": actBack,
		"j": actMoveDown, "down": actMoveDown,
		"k": actMoveUp, "up": actMoveUp,
		"J": actScrollDown, "K": actScrollUp,
		"pgdown": actPageDown, "ctrl+d": actPageDown,
		"pgup": actPageUp, "ctrl+u": actPageUp,
		"a": actApprove, "n": actDeny,
		"enter": actOpen, "b": actJumpToBlock, "w": actSendMessage,
		"i": actInfo, "u": actResume, "x": actClose,
		":": actPalette, "ctrl+p": actPalette,
	},
	ctxWizard: {
		"s": actWizardSetDefault,
		"f": actWizardFinishDefaults,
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
			warnings = append(warnings, fmt.Sprintf("%s: unknown section [keys.%s] (use [keys.main], [keys.detail], [keys.inbox] or [keys.wizard])", path, ctxName))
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
	if ctx == ctxWizard {
		return action == actWizardSetDefault || action == actWizardFinishDefaults
	}
	for _, c := range commandTable {
		if !c.hasAction(action) {
			continue
		}
		for _, place := range c.places {
			if place.ctx == ctx {
				return true
			}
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
	case key == ":":
		return 5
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

func (k keyMap) first(ctx keyContext, action keyAction) string {
	if keys := k.keysFor(ctx, action); len(keys) > 0 {
		return keys[0]
	}
	return ""
}

func (k keyMap) firstOutside(ctx keyContext, action keyAction, above keyContext) string {
	for _, key := range k.keysFor(ctx, action) {
		if k.action(above, key) == "" {
			return key
		}
	}
	return ""
}
