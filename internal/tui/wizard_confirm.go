package tui

import (
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Kareeme246/dispatch/internal/model"
)

const enterRestTime = 500 * time.Millisecond

func (w *dispatchWizard) enterRested() bool {
	now := time.Now()
	if w.now != nil {
		now = w.now()
	}
	rested := now.Sub(w.lastEnterAt) >= enterRestTime
	w.lastEnterAt = now
	return rested
}

func (w *dispatchWizard) approve() model.DispatchRequest {
	w.req.DeliveryMethod = model.Delivery{Review: w.req.ReviewMethod, Merge: w.req.MergePolicy}.LegacyMethod()
	return w.req
}

func (w *dispatchWizard) updateConfirmStep(msg tea.Msg) (done bool, cancelled bool, req model.DispatchRequest, cmd tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return false, false, model.DispatchRequest{}, nil
	}
	switch keyMsg.String() {
	case "y", "Y":
		return true, false, w.approve(), nil
	case "x":
		if w.cancelRequested() {
			return false, true, model.DispatchRequest{}, nil
		}
		return false, false, model.DispatchRequest{}, nil
	case "enter":
		if w.enterRested() {
			return true, false, w.approve(), nil
		}
	case "esc", "q", "h", "left", "backspace":
		w.stepIdx--
		w.syncCursorForCurrentStep()
	case "J", "pgdown", "ctrl+d":
		w.issueScroll += 4
	case "K", "pgup", "ctrl+u":
		w.issueScroll = maxInt(0, w.issueScroll-4)
	case "o":
		if u := w.resolvedURL(); u != "" {
			return false, false, model.DispatchRequest{}, openExternalURLCmd(u)
		}
	}
	return false, false, model.DispatchRequest{}, nil
}

func (w *dispatchWizard) renderConfirmStep(st styles, width int) []string {
	subject := "this issue"
	if n := len(w.issues); n > 1 {
		subject = fmt.Sprintf("these %d issues", n)
	}
	room := maxInt(10, width-3)
	return []string{
		"   " + st.rowNormal.Render(truncateText("Start an agent on "+subject+"?", room)),
		"   " + st.stepCurrent.Render("Enter/y") + st.rowMuted.Render(truncateText(" dispatch · Esc go back", room-7)),
	}
}
