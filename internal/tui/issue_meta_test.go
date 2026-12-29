package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/tools"
	xansi "github.com/charmbracelet/x/ansi"
)

func richIssue() model.Issue {
	return model.Issue{
		Source: "linear", ID: "ENG-1", Title: "Make the issue view easier to scan",
		State: "In Progress", StateType: "started", Assignee: "ana",
		Priority: 2, PriorityLabel: "High",
		Labels: []string{"Improvement", "UI"}, LabelColors: map[string]string{"Improvement": "#4ea7fc"},
	}
}

func TestIssueRowDropsLabelThenAssigneeWhenNarrow(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.issues = []model.Issue{richIssue()}
	row := func(width int) string {
		out := xansi.Strip(m.renderIssueRow(m.issues[0], width, false, false))
		if lipgloss.Width(out) > width {
			t.Fatalf("row wider than %d: %q", width, out)
		}
		if !strings.HasPrefix(out, "◐ ◆ ENG-1") {
			t.Fatalf("expected state glyph and id to stay: %q", out)
		}
		return out
	}
	if wide := row(100); !strings.Contains(wide, "Improvement") || !strings.Contains(wide, "+1") || !strings.Contains(wide, "◉ ana") {
		t.Fatalf("expected label and assignee when wide: %q", wide)
	}
	if mid := row(45); strings.Contains(mid, "Improvement") || !strings.Contains(mid, "◉ ana") {
		t.Fatalf("expected the label to drop first: %q", mid)
	}
	if narrow := row(32); strings.Contains(narrow, "◉") {
		t.Fatalf("expected the assignee to drop too: %q", narrow)
	}
}

func TestIssueMetaStylesAndMissingMetadata(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	st := m.styles
	badge := joinMetaParts(st, st.issueMetaParts(richIssue(), true, true), 120)
	m.cfg.UI.IssueMetaStyle = config.IssueMetaLabel
	label := joinMetaParts(st, st.issueMetaParts(richIssue(), true, true), 120)
	if strings.Contains(xansi.Strip(badge), "● Improvement") || !strings.Contains(xansi.Strip(label), "● Improvement") {
		t.Fatalf("expected the styles to differ:\n%q\n%q", badge, label)
	}
	if !strings.Contains(badge, "48;2;") || strings.Contains(label, "48;2;") {
		t.Fatalf("expected only badge style to fill a background:\n%q\n%q", badge, label)
	}
	for _, want := range []string{"◐ In Progress", "▮▮▮ High", "◉ ana", "● UI"} {
		if !strings.Contains(xansi.Strip(label), want) {
			t.Fatalf("expected %q in %q", want, xansi.Strip(label))
		}
	}

	bare := model.Issue{Source: "tracker", ID: "T-1", State: "open"}
	if got := xansi.Strip(joinMetaParts(st, st.issueMetaParts(bare, true, true), 80)); strings.Contains(got, "unassigned") || !strings.Contains(got, "⊙ open") {
		t.Fatalf("expected only the state for a connector without metadata, got %q", got)
	}
}

func TestMetaColoursStayReadableOnEveryBackground(t *testing.T) {
	for _, palette := range []TerminalPalette{KanagawaPalette(), {Background: "#ffffff", Foreground: "#1a1a1a"}} {
		st := stylesFromTheme(FromTerminalPalette("x", palette))
		for _, colour := range []string{"#000000", "#ffffff", "#1f1f28", "#ffff00", "#4ea7fc"} {
			got := st.readable(colour, st.theme.PanelBg)
			if contrastRatio(got, st.theme.PanelBg) < minTextContrast {
				t.Fatalf("%s on %s became unreadable %s", colour, st.theme.PanelBg, got)
			}
		}
	}
}

func TestFitHintsKeepsHelpKey(t *testing.T) {
	line := footerLine{selection: []string{"enter jump", "s suspend", "x close", "i details"}, settings: ", settings", fixed: []string{"? keys", "^P commands"}}
	for width, want := range map[int]string{
		80: "enter jump · s suspend · x close · i details , settings · ? keys · ^P commands",
		68: "enter jump · s suspend · x close · i details ? keys · ^P commands",
		60: "enter jump · s suspend · x close ? keys · ^P commands",
		34: "enter jump ? keys · ^P commands",
		20: "? keys · ^P commands",
		12: "? keys",
	} {
		got := line.spread(width)
		if lipgloss.Width(got) != width || strings.Join(strings.Fields(got), " ") != want {
			t.Fatalf("width %d: %q", width, got)
		}
	}
}

func TestHelpOverlayScrollsToEveryBinding(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 80, 24
	m.showHelp = true
	seen := ""
	for range 200 {
		seen += viewText(m)
		sendKey(m, "j")
	}
	for _, want := range []string{"Move down / up", "Run: show or hide debug details", "override keys"} {
		if !strings.Contains(seen, want) {
			t.Fatalf("expected %q to be reachable by scrolling", want)
		}
	}
	sendKey(m, "esc")
	if m.showHelp || m.helpScroll != 0 {
		t.Fatal("expected esc to close and reset the help overlay")
	}
}

func TestFooterKeepsHelpKeyNextToUpdatePill(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.updateNotice = &tools.UpdateNotice{LatestVersion: "v9.9.9", UpdateAvail: true}
	for _, width := range []int{80, 160} {
		footer := xansi.Strip(m.renderFooter(width))
		if !strings.Contains(footer, "? keys") || !strings.Contains(footer, "v9.9.9") || lipgloss.Width(footer) > width {
			t.Fatalf("width %d: %q", width, footer)
		}
	}
}
