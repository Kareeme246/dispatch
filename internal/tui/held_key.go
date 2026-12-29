package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

type heldKey struct {
	key string
	at  time.Time
}

func (h *heldKey) start(press tea.KeyPressMsg) {
	h.key, h.at = press.String(), time.Now()
}

func (h *heldKey) swallow(press tea.KeyPressMsg) bool {
	if h.key == "" {
		return false
	}
	if press.String() == h.key && (press.IsRepeat || time.Since(h.at) < enterRestTime) {
		h.at = time.Now()
		return true
	}
	h.key = ""
	return false
}

func (k keyMap) opens(key string) bool {
	return key == "enter" || k.action(ctxMain, key) == actOpen || k.action(ctxDetail, key) == actOpen
}
