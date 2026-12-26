package tui

import (
	"strings"
	"testing"

	xansi "github.com/charmbracelet/x/ansi"
)

func TestOverlayToastReservesActionBarWithinMaxHeight(t *testing.T) {
	st := defaultStyles()
	st.overlayToast = "saved draft"
	body := make([]string, 30)
	for i := range body {
		body[i] = "body line"
	}
	out := xansi.Strip(renderOverlayFrame(st, overlaySpec{
		title:        "toast budget",
		body:         body,
		hint:         "esc close",
		primaryLabel: " enter save ",
		cancelLabel:  " esc close ",
		minBodyLines: 4,
		boxWidth:     60,
		maxHeight:    20,
	}))
	lines := strings.Split(out, "\n")
	if len(lines) > 20 {
		t.Fatalf("overlay height %d exceeds maxHeight 20:\n%s", len(lines), out)
	}
	if !strings.Contains(out, "esc close") || !strings.Contains(out, "enter save") {
		t.Fatalf("expected action bar to remain visible alongside toast:\n%s", out)
	}
	if !strings.Contains(out, "saved draft") {
		t.Fatalf("expected toast row in overlay:\n%s", out)
	}
}
