package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

func TestHelpListsEveryKeyBindingDocForItsContext(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 160, 120
	specs := allHelpRowSpecs()
	for ctx, docs := range keyBindingDocs {
		for _, doc := range docs {
			covered := false
			for _, spec := range specs {
				if spec.ctx != ctx {
					continue
				}
				for _, action := range spec.actions {
					if action == doc.action {
						covered = true
					}
				}
			}
			if !covered {
				t.Fatalf("help specs are missing %s context action %s", ctx, doc.action)
			}
		}
	}
	sendKey(m, "?")
	help := viewText(m)
	if !strings.Contains(help, "key bindings") {
		t.Fatalf("help overlay did not open:\n%s", help)
	}
	for _, want := range []string{
		"Shift+P", "Prune old runs",
		"R", "Open no-mistakes review",
		"Jump to the agent's Rex block",
		"Show run details",
		"Resume a stopped run",
		"Close a run and clean up its worktree",
		"modal keys are fixed",
	} {
		if !strings.Contains(help, want) {
			t.Fatalf("help is missing %q:\n%s", want, help)
		}
	}
}

func TestHelpDerivesKeysPathAndCloseHintFromConfigAndKeymap(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	customHome := filepath.Join(t.TempDir(), "custom-dispatch")
	if err := os.MkdirAll(customHome, 0o700); err != nil {
		t.Fatal(err)
	}
	m.cfg.BaseDir = customHome
	m.width, m.height = 140, 90
	sendKey(m, "?")
	help := viewText(m)
	if !strings.Contains(help, "keys.toml") {
		t.Fatalf("help did not show the derived keys file:\n%s", help)
	}
	if got, want := m.keysPath(), filepath.Join(customHome, "keys.toml"); got != want {
		t.Fatalf("keysPath() = %q, want %q", got, want)
	}
	if strings.Contains(help, "~/.dispatch/keys.toml") {
		t.Fatalf("help still hardcodes the default keys path:\n%s", help)
	}
	sendKey(m, "esc")

	m.cfg.BaseDir = ""
	t.Setenv("DISPATCH_HOME", customHome)
	if got, want := m.keysPath(), filepath.Join(customHome, "keys.toml"); got != want {
		t.Fatalf("keysPath() = %q, want %q", got, want)
	}

	keysPath := filepath.Join(t.TempDir(), "keys.toml")
	if err := os.WriteFile(keysPath, []byte("[keys.main]\nesc = \"no_op\"\n\"?\" = \"no_op\"\nz = \"help\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	km, warnings := loadKeyMap(keysPath)
	if len(warnings) != 0 {
		t.Fatalf("unexpected key warnings: %v", warnings)
	}
	m.keys = km
	m.showHelp = true
	help = viewText(m)
	if !strings.Contains(help, "h or z to close") {
		t.Fatalf("help close hint not derived from the keymap:\n%s", help)
	}
	sendKey(m, "z")
	if m.showHelp {
		t.Fatal("rebound help key did not close the help overlay")
	}
}

func TestHelpSupportsTopBottomAndFitsInsideModals(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 80, 24
	m.showHelp = true
	if !strings.Contains(viewText(m), "workspace") {
		t.Fatalf("initial help view missing the top:\n%s", viewText(m))
	}
	sendKey(m, "G")
	if m.helpScroll == 0 || !strings.Contains(viewText(m), "Ctrl+S") {
		t.Fatalf("G did not jump to the bottom of help:\n%s", viewText(m))
	}
	sendKey(m, "g")
	if m.helpScroll != 0 || !strings.Contains(viewText(m), "workspace") {
		t.Fatalf("g did not jump back to the top of help:\n%s", viewText(m))
	}
	sendKey(m, "esc")

	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settings modal")
	}
	sendKey(m, "?")
	if !m.showHelp || !strings.Contains(viewText(m), "key bindings") {
		t.Fatalf("help is not reachable from a modal:\n%s", viewText(m))
	}
	if m.settingsModal == nil {
		t.Fatal("opening help must keep the underlying modal open")
	}
	sendKey(m, "esc")
	if m.showHelp || m.settingsModal == nil {
		t.Fatalf("closing help must return to the modal (help=%v settings=%v)", m.showHelp, m.settingsModal != nil)
	}
	sendKey(m, "esc")

	m.openMessages()
	sendKey(m, "?")
	if !m.showHelp {
		t.Fatal("help is not reachable from the message log")
	}
	sendKey(m, "esc")
	if m.messagesOverlay == nil {
		t.Fatal("closing help must return to the message log")
	}
}

func TestConditionalFooterHints(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 180, 36
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issueCursor = 0

	noLink := model.Issue{Source: "github", ID: "42", Title: "No link yet", State: "open"}
	m.issues[0].URL = ""
	m.issueDetailCache[issueDetailKey("alpha", "github", "42")] = &model.IssueDetail{Issue: noLink, Body: "Body"}
	m.openSelectedIssueDetail()
	_ = viewText(m)
	if hints := m.detailFooterHints(); strings.Contains(hints, "open link") {
		t.Fatalf("issue detail advertised open link without a URL: %q", hints)
	}
	m.issueDetail = nil

	withLink := noLink
	withLink.URL = "https://github.com/acme/alpha/issues/42"
	m.issueDetailCache[issueDetailKey("alpha", "github", "42")] = &model.IssueDetail{Issue: withLink, Body: "Body"}
	m.openSelectedIssueDetail()
	_ = viewText(m)
	if hints := m.detailFooterHints(); !strings.Contains(hints, "o open link") {
		t.Fatalf("issue detail with a URL did not advertise open link: %q", hints)
	}
	m.issueDetail = nil

	longRun := model.Run{
		ID: "run-long", Project: "alpha", Source: "github", IssueID: "9", IssueTitle: "Long run",
		Status: model.RunFailed, ErrorMsg: strings.Repeat("boom error detail ", 300),
		LastOutputTail: strings.Repeat("output line\n", 20),
	}
	m.openRunDetail(longRun, "")
	_ = viewText(m)
	if hints := m.detailFooterHints(); !strings.Contains(hints, "j/k scroll") {
		t.Fatalf("overflowing run detail did not advertise scroll keys: %q", hints)
	}
	m.runDetail = nil

	activeRun := model.Run{
		ID: "run-review", Project: "alpha", Source: "github", IssueID: "10", IssueTitle: "Review",
		Status: model.RunWorking, RexSessionID: "sess", RexBlockID: "block", WorktreePath: "/tmp/wt",
	}
	m.openRunDetail(activeRun, "")
	_ = viewText(m)
	if hints := m.detailFooterHints(); !strings.Contains(hints, "R review") {
		t.Fatalf("active run detail did not advertise review: %q", hints)
	}
	activeRun.RexBlockID = ""
	m.openRunDetail(activeRun, "")
	_ = viewText(m)
	if hints := m.detailFooterHints(); strings.Contains(hints, "R review") {
		t.Fatalf("run detail advertised review without a Rex block: %q", hints)
	}
	m.runDetail = nil

	m.mainTab = tabAgents
	m.agentCursor = 0
	m.runs = []model.Run{{ID: "r1", Project: "alpha", Status: model.RunWorking, StatusMsg: "working"}}
	if hint := m.runsTabActionHint(); strings.Contains(hint, "jump") {
		t.Fatalf("list footer advertised jump for a run without a live Rex block: %q", hint)
	}
	m.runs[0].RexSessionID = "sess-1"
	if hint := m.runsTabActionHint(); !strings.Contains(hint, "b jump") {
		t.Fatalf("list footer did not advertise jump for a focusable run: %q", hint)
	}
	m.runs = nil
	if hint := m.runsTabActionHint(); hint != "" {
		t.Fatalf("empty list footer should not advertise a jump key: %q", hint)
	}
}

func TestStyleContrastAcrossKeepsAndLightThemeFixture(t *testing.T) {
	lightSource := strings.Join([]string{
		"background = #ffffff",
		"foreground = #1a1a1a",
		"selection-background = #e8e8e8",
	}, "\n")
	pal, err := ParseGhosttyTheme(lightSource)
	if err != nil {
		t.Fatal(err)
	}
	lightTheme := FromTerminalPalette("light-fixture", pal)
	for name, colour := range map[string]string{
		"accent": lightTheme.Accent,
		"green":  lightTheme.Green,
		"teal":   lightTheme.Teal,
		"yellow": lightTheme.Yellow,
		"mauve":  lightTheme.Mauve,
		"red":    lightTheme.Red,
	} {
		if got := contrastRatio(colour, lightTheme.PanelBg); got < minTextContrast {
			t.Fatalf("light theme fallback %s (%s) contrast %.2f < %.1f", name, colour, got, minTextContrast)
		}
	}
	for name, st := range map[string]styles{
		"kanagawa": stylesFromTheme(KanagawaTheme()),
		"light":    stylesFromTheme(lightTheme),
	} {
		if failures := styleContrastFailures(st); len(failures) > 0 {
			t.Fatalf("%s theme contrast failures:\n%s", name, strings.Join(failures, "\n"))
		}
	}
}

func styleContrastFailures(st styles) []string {
	var failures []string
	check := func(name string, style lipgloss.Style) {
		fg := style.GetForeground()
		if _, unset := fg.(lipgloss.NoColor); unset || fg == nil {
			return
		}
		bgHex := st.theme.PanelBg
		bg := style.GetBackground()
		if _, unset := bg.(lipgloss.NoColor); !unset && bg != nil {
			bgHex = colourHex(bg)
		}
		fgHex := colourHex(fg)
		if got := contrastRatio(fgHex, bgHex); got < minTextContrast {
			failures = append(failures, fmt.Sprintf("%s: fg %s on %s = %.2f < %.1f", name, fgHex, bgHex, got, minTextContrast))
		}
	}
	decorative := map[string]bool{"dividerMuted": true, "dividerActive": true, "overlayRule": true}
	v := reflect.ValueOf(&st).Elem()
	typ := v.Type()
	styleType := reflect.TypeOf(lipgloss.Style{})
	for i := 0; i < v.NumField(); i++ {
		field := typ.Field(i)
		if field.Type != styleType || decorative[field.Name] {
			continue
		}
		value := reflect.NewAt(field.Type, unsafe.Pointer(v.Field(i).UnsafeAddr())).Elem()
		style, ok := value.Interface().(lipgloss.Style)
		if !ok {
			continue
		}
		check(field.Name, style)
	}
	for name, style := range map[string]lipgloss.Style{
		"input.Focused.Text":           st.inputStyles.Focused.Text,
		"input.Focused.Placeholder":    st.inputStyles.Focused.Placeholder,
		"input.Focused.Suggestion":     st.inputStyles.Focused.Suggestion,
		"input.Focused.Prompt":         st.inputStyles.Focused.Prompt,
		"input.Blurred.Text":           st.inputStyles.Blurred.Text,
		"input.Blurred.Placeholder":    st.inputStyles.Blurred.Placeholder,
		"input.Blurred.Prompt":         st.inputStyles.Blurred.Prompt,
		"textarea.Focused.Text":        st.textareaStyles.Focused.Text,
		"textarea.Focused.Placeholder": st.textareaStyles.Focused.Placeholder,
		"textarea.Focused.Prompt":      st.textareaStyles.Focused.Prompt,
		"textarea.Blurred.Text":        st.textareaStyles.Blurred.Text,
		"textarea.Blurred.Placeholder": st.textareaStyles.Blurred.Placeholder,
		"paneInput.focused":            st.paneInputBar(true),
		"paneInput.blurred":            st.paneInputBar(false),
		"status.working":               st.statusStyle(model.RunWorking),
		"status.finished":              st.statusStyle(model.RunFinished),
		"status.blocked":               st.statusStyle(model.RunBlocked),
		"status.failed":                st.statusStyle(model.RunFailed),
		"status.idle":                  st.statusStyle(model.RunIdle),
		"status.queued":                st.statusStyle(model.RunQueued),
		"status.cancelled":             st.statusStyle(model.RunCancelled),
		"pr.open":                      st.prStateStyle("open"),
		"pr.closed":                    st.prStateStyle("closed"),
		"pr.merged":                    st.prStateStyle("merged"),
	} {
		check(name, style)
	}
	return failures
}

func TestCancelledAndClosedGlyphsAndPRLabelsCarryStateText(t *testing.T) {
	st := defaultStyles()
	closedGlyph, _ := st.stateMark(model.Issue{State: "closed", StateType: "closed"})
	mergedGlyph, _ := st.stateMark(model.Issue{State: "merged", StateType: "merged"})
	cancelledGlyph, _ := st.stateMark(model.Issue{State: "cancelled", StateType: "cancelled"})
	duplicateGlyph, _ := st.stateMark(model.Issue{State: "duplicate", StateType: "duplicate"})
	if closedGlyph == cancelledGlyph || mergedGlyph == cancelledGlyph || cancelledGlyph != duplicateGlyph {
		t.Fatalf("glyphs closed=%q merged=%q cancelled=%q duplicate=%q", closedGlyph, mergedGlyph, cancelledGlyph, duplicateGlyph)
	}
	if got := formatPRBadge(17, "open"); got != "PR #17 open" {
		t.Fatalf("open PR label = %q", got)
	}
	if got := formatPRBadge(17, "closed"); got != "PR #17 closed" {
		t.Fatalf("closed PR label = %q", got)
	}
	if got := formatPRBadge(17, "merged"); got != "PR #17 ✓ merged" {
		t.Fatalf("merged PR label = %q", got)
	}
	m, _, _, _ := newTestHarnessModel(t)
	openRun := model.Run{ID: "r-open", Status: model.RunFinished, PRNumber: 17, PRState: "open"}
	closedRun := model.Run{ID: "r-closed", Status: model.RunFinished, PRNumber: 17, PRState: "closed"}
	if openTag, closedTag := m.agentTag(openRun, groupDone).text, m.agentTag(closedRun, groupDone).text; openTag == closedTag || !strings.Contains(openTag, "open") || !strings.Contains(closedTag, "closed") {
		t.Fatalf("run tags do not distinguish PR state: open=%q closed=%q", openTag, closedTag)
	}
}

func TestInboxCardShowsRunStatusGlyphAndStylesErrors(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 160, 45
	m.activePane, m.mainTab = paneMain, tabAgents
	now := time.Now()
	run := model.Run{
		ID: "run-crashed-card", Project: "alpha", Source: "github", IssueID: "7",
		IssueTitle: "Crashed card", Status: model.RunFailed, ErrorMsg: "agent crashed",
		UpdatedAt: now, FinishedAt: &now,
	}
	card := m.buildInboxCard(run, 1, 60, true, true, now)
	plain := xansi.Strip(strings.Join(card.lines, "\n"))
	if !strings.Contains(plain, "✗") || !strings.Contains(plain, "agent crashed") {
		t.Fatalf("inbox card is missing the failed glyph or error note:\n%s", plain)
	}
	raw := strings.Join(card.lines, "\n")
	if !strings.Contains(raw, m.styles.errorLine.Render("agent crashed · just now")) {
		t.Fatalf("inbox error note is not rendered with the error style:\n%q", raw)
	}
}

func TestAwaitingMergePRProblemPopulatesLabelAndNote(t *testing.T) {
	run := model.Run{
		ID: "run-pr-problem", Project: "alpha", Source: "github", IssueID: "17",
		Status: model.RunAwaitingMerge, PRNumber: 17, PRState: "open",
		PRProblem: "PR #17 has failing CI checks: verify",
	}
	if got := waitingLabel(run); got != "PR problem" {
		t.Fatalf("waitingLabel = %q, want PR problem", got)
	}
	if got := agentMessage(run, groupNeedsYou); got != run.PRProblem {
		t.Fatalf("agentMessage = %q, want %q", got, run.PRProblem)
	}
}

func TestIssueExploreAndCrumbUseTheSharedBadgeAndOpenedBy(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 120, 36
	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issueCursor = 0
	cmd := sendKey(m, "I")
	pumpCmd(m, cmd)
	if m.issueDetail == nil {
		t.Fatal("expected issue explore view")
	}
	view := viewText(m)
	if !strings.Contains(view, "◇ gh#42 · GitHub") || !strings.Contains(view, "opened by") {
		t.Fatalf("issue explore did not use the shared badge or opened-by label:\n%s", view)
	}
	if strings.Contains(view, "◇ #42") {
		t.Fatalf("issue explore still shows the mismatched #42 badge:\n%s", view)
	}
	header := xansi.Strip(m.renderMainHeader(m.computeLayout(), true, 1))
	if !strings.Contains(header, "Issue gh#42") || strings.Contains(header, "Issue #42") {
		t.Fatalf("focus breadcrumb uses a mismatched badge: %q", header)
	}
}

func TestModalSelectedRowsDoNotLookLikePrimaryButtons(t *testing.T) {
	st := defaultStyles()
	row := renderOverlayChoiceRow(st, 40, "pick me", true)
	frame := renderActionBar(st, 40, " enter apply ", " esc cancel ")
	rowBg := bgSequence(lipgloss.Color(st.theme.Surface1))
	primaryBg := bgSequence(lipgloss.Color(st.theme.Accent))
	if !strings.Contains(row, rowBg) || strings.Contains(row, primaryBg) {
		t.Fatalf("selected row should use the row selection background, not the primary fill:\n%q", row)
	}
	if !strings.Contains(frame, primaryBg) {
		t.Fatalf("primary action should keep the accent fill:\n%q", frame)
	}
}

func TestHighTrafficNoOpsToast(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 120, 36
	m.activePane = paneMain
	m.runs = nil

	m.mainTab = tabAgents
	m.toastText = ""
	sendKey(m, "enter")
	if !m.toastErr || !strings.Contains(m.toastText, "No agent run selected") {
		t.Fatalf("Enter on empty Agents did not toast: %q", m.toastText)
	}
	m.mainTab = tabHistory
	m.toastText = ""
	sendKey(m, "enter")
	if !m.toastErr || !strings.Contains(m.toastText, "No past run selected") {
		t.Fatalf("Enter on empty History did not toast: %q", m.toastText)
	}

	m.mainTab = tabAgents
	m.toastText = ""
	sendKey(m, "space")
	if m.toastText == "" || !strings.Contains(m.toastText, "Issues tab") {
		t.Fatalf("Space outside Issues did not toast: %q", m.toastText)
	}
}

func TestUnavailableRunDetailActionsToast(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 120, 36
	run := model.Run{
		ID: "run-unavailable", Project: "alpha", Source: "github", IssueID: "8",
		IssueTitle: "Done", Status: model.RunFinished,
	}
	m.openRunDetail(run, "")
	for _, key := range []string{"R", "u", "o", "s"} {
		m.toastText, m.toastErr = "", false
		sendKey(m, key)
		if strings.TrimSpace(m.toastText) == "" {
			t.Fatalf("%s on unavailable run detail was silent", key)
		}
	}
}

func TestStoreReadErrorsToastAndLogOnceWhileKeepingData(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	priorProjects := len(m.projects)
	priorRuns := len(m.runs)
	if priorProjects == 0 || priorRuns == 0 {
		t.Fatalf("test harness has no prior data")
	}
	if err := os.WriteFile(m.cfg.StatePath(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.messages = nil
	m.toastText, m.toastErr = "", false

	m.loadProjectsFromStore()
	if len(m.projects) != priorProjects {
		t.Fatalf("store error dropped prior projects: %d -> %d", priorProjects, len(m.projects))
	}
	if !m.toastErr || !strings.Contains(m.toastText, "Could not read projects from store") {
		t.Fatalf("store project error was not reported: %q", m.toastText)
	}
	firstMessages := len(m.messages)
	m.loadProjectsFromStore()
	if len(m.messages) != firstMessages {
		t.Fatalf("store project error logged repeatedly: %d -> %d", firstMessages, len(m.messages))
	}

	m.loadRunsFromStore()
	if len(m.runs) != priorRuns {
		t.Fatalf("store error dropped prior runs: %d -> %d", priorRuns, len(m.runs))
	}
	if !strings.Contains(m.toastText, "Could not read runs from store") || len(m.messages) != firstMessages+1 {
		t.Fatalf("store run error was not reported once: %q (%d messages)", m.toastText, len(m.messages))
	}
}

func TestRunDetailTailShowsOmittedMarker(t *testing.T) {
	code := 1
	run := model.Run{
		ID: "run-tail", Project: "alpha", Source: "github", IssueID: "5",
		IssueTitle: "Tail", Status: model.RunFailed, ExitCode: &code, ErrorMsg: "failed",
		LastOutputTail: strings.Join([]string{"l1", "l2", "l3", "l4", "l5", "l6", "l7", "l8", "l9", "l10"}, "\n"),
	}
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 120, 60
	m.openRunDetail(run, "")
	view := viewText(m)
	if !strings.Contains(view, "earlier output omitted") {
		t.Fatalf("truncated tail has no omitted marker:\n%s", view)
	}
	if strings.Contains(view, "l1\n") && strings.Contains(view, "l2\n") {
		t.Fatalf("truncated tail still shows dropped lines:\n%s", view)
	}
}

func TestMessagesOverlayEmptyHintClearConfirmationAndPaging(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 120, 24
	m.openMessages()
	empty := viewText(m)
	if !strings.Contains(empty, "esc close") || strings.Contains(empty, "y copy") || strings.Contains(empty, "c clear") {
		t.Fatalf("empty messages overlay should only advertise esc close:\n%s", empty)
	}

	m.setToast("first", false)
	m.setToast("second", false)
	view := viewText(m)
	if !strings.Contains(view, "c clear") {
		t.Fatalf("non-empty messages overlay missing clear hint:\n%s", view)
	}
	sendKey(m, "c")
	if len(m.messages) != 2 {
		t.Fatal("first c cleared messages without confirmation")
	}
	if view := viewText(m); !strings.Contains(view, "press c again") {
		t.Fatalf("clear confirmation hint missing:\n%s", view)
	}
	sendKey(m, "c")
	if len(m.messages) != 0 {
		t.Fatal("second c did not clear the message log")
	}

	long := strings.Repeat("wrapped line of text ", 80)
	m.messages = messageLog{{at: time.Now(), text: long}}
	m.messagesOverlay = &messagesOverlay{}
	page := m.messagesOverlayPageRows()
	if page <= 1 {
		t.Fatalf("expected a page larger than one row, got %d", page)
	}
	m.updateMessagesOverlay(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if m.messagesOverlay.scroll != page {
		t.Fatalf("PgDn scrolled %d rows, want a page of %d", m.messagesOverlay.scroll, page)
	}
	m.updateMessagesOverlay(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.messagesOverlay.scroll != 0 {
		t.Fatalf("PgUp did not return to the top, got %d", m.messagesOverlay.scroll)
	}
}

func TestSingleFocusInvariantAcrossTabsViewsAndModals(t *testing.T) {
	selectBg := bgSequence(lipgloss.Color(KanagawaTheme().Surface1))
	m, _, _, _ := newTestHarnessModel(t)
	m.width, m.height = 120, 36

	for _, tab := range []mainTab{tabAgents, tabIssues, tabHistory} {
		m.mainTab = tab
		m.activePane = paneProjects
		lay := m.computeLayout()
		if !strings.Contains(m.renderProjectsPane(lay), selectBg) {
			t.Fatalf("tab %v: projects pane lost its single focus highlight", tab)
		}
		if strings.Contains(m.renderMainPane(lay), selectBg) {
			t.Fatalf("tab %v: unfocused main pane has a focus highlight", tab)
		}
		m.activePane = paneMain
		lay = m.computeLayout()
		if strings.Contains(m.renderProjectsPane(lay), selectBg) {
			t.Fatalf("tab %v: unfocused projects pane has a focus highlight", tab)
		}
		if tab != tabHistory && !strings.Contains(m.renderMainPane(lay), selectBg) {
			t.Fatalf("tab %v: focused main pane lost its selection highlight", tab)
		}
	}

	m.activePane = paneMain
	m.mainTab = tabIssues
	m.issueCursor = 0
	pumpCmd(m, sendKey(m, "I"))
	lay := m.computeLayout()
	if strings.Contains(m.renderProjectsPane(lay), selectBg) {
		t.Fatal("issue detail focus view must not leave the sidebar highlighted")
	}
	if strings.Contains(m.renderMainPane(lay), selectBg) {
		t.Fatal("issue detail focus view should not draw a list-selection highlight")
	}
	sendKey(m, "esc")
	m.mainTab = tabAgents
	m.agentCursor = 0
	m.openRunDetail(m.runs[0], "")
	lay = m.computeLayout()
	if strings.Contains(m.renderProjectsPane(lay), selectBg) || strings.Contains(m.renderMainPane(lay), selectBg) {
		t.Fatal("run detail focus view should have no list-selection highlight")
	}
	sendKey(m, "esc")
	sendKey(m, ",")
	if m.settingsModal == nil {
		t.Fatal("expected settings modal")
	}
	modal := viewText(m)
	_ = modal
	if strings.Count(xansi.Strip(viewText(m)), "▸") > 1 {
		t.Fatalf("settings modal should have a single focused row marker:\n%s", modal)
	}
	sendKey(m, "esc")
}
