package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Kareeme246/dispatch/internal/approval"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	inboxMinTerminalWidth = 140
	inboxMinWidth         = 36
	inboxMaxWidth         = 64
	inboxPreviewLines     = 3
	inboxSettleTime       = 700 * time.Millisecond
	inboxPageLines        = 8
)

type inboxState struct {
	focused         bool
	runID           string
	index           int
	hash            string
	scroll          int
	readHash        string
	changedAt       time.Time
	sending         map[string]bool
	sendingSeq      map[string]int
	cancels         map[string]context.CancelFunc
	designArmedRun  string
	designArmedHash string
}

type runActedMsg struct {
	runID string
	kind  model.RunActionKind
	res   ipc.RunActionResult
	err   error
	seq   int
}

func (m *Model) inboxRuns() []model.Run {
	return m.agentGroups()[groupNeedsYou]
}

func (m *Model) inboxVisible() bool {
	return m.isAgentsTab() && !m.hasFocusView() && len(m.inboxRuns()) > 0
}

func (m *Model) inboxFocused() bool {
	return m.inbox.focused && m.activePane == paneMain && m.inboxVisible()
}

func (m *Model) inboxWide() bool { return m.computeLayout().width >= inboxMinTerminalWidth }

func (m *Model) inboxWidth(mainInner int) int {
	return maxInt(inboxMinWidth, minInt(inboxMaxWidth, mainInner*42/100))
}

func (m *Model) focusInbox() {
	if !m.inboxVisible() {
		m.setToast("No agent needs you right now", false)
		return
	}
	m.activePane = paneMain
	m.inbox.focused = true
	if run, ok := m.selectedRun(); ok {
		m.showInboxCard(run.ID)
	}
	m.syncInbox(true)
}

func (m *Model) jumpToInbox() tea.Cmd {
	m.closeFocusView()
	cmd := m.selectMainTab(tabAgents)
	m.focusInbox()
	return cmd
}

func (m *Model) hasInboxCard(runID string) bool {
	return m.inboxVisible() && slices.ContainsFunc(m.inboxRuns(), func(r model.Run) bool { return r.ID == runID })
}

func (m *Model) openInboxCard(run model.Run) tea.Cmd {
	cmd := m.jumpToInbox()
	m.showInboxCard(run.ID)
	return cmd
}

func (m *Model) showInboxCard(runID string) {
	if runID == m.inbox.runID || !m.hasInboxCard(runID) {
		return
	}
	m.selectInboxRun(runID)
	m.inbox.hash, m.inbox.scroll = "", 0
	m.clearDesignArmed()
	m.syncInbox(true)
}

func (m *Model) selectInboxRun(runID string) {
	for i, r := range m.inboxRuns() {
		if r.ID == runID {
			m.inbox.runID, m.inbox.index = r.ID, i
		}
	}
}

func (m *Model) inboxRun() (model.Run, bool) {
	for _, r := range m.inboxRuns() {
		if r.ID == m.inbox.runID {
			return r, true
		}
	}
	return model.Run{}, false
}

func (m *Model) syncInbox(byUser bool) {
	runs := m.inboxRuns()
	if len(runs) == 0 {
		m.inbox.focused = false
		m.inbox.runID, m.inbox.hash, m.inbox.index = "", "", 0
		return
	}
	run, ok := m.inboxRun()
	if ok {
		m.selectInboxRun(run.ID)
	} else {
		m.inbox.index = maxInt(0, minInt(m.inbox.index, len(runs)-1))
		run = runs[m.inbox.index]
	}
	approve, _ := run.Action(model.ActionApprove)
	actionHash := approve.PromptHash
	if _, ok := run.Action(model.ActionApproveDesign); ok {
		actionHash = "design:" + designGateHash(run)
	}
	if run.ID != m.inbox.runID || actionHash != m.inbox.hash {
		m.inbox.runID, m.inbox.hash, m.inbox.scroll = run.ID, actionHash, 0
		m.clearDesignArmed()
		if !byUser {
			m.inbox.changedAt = time.Now()
		}
	}
	if m.inboxFocused() && !m.hasOpenModal() && approve.PromptHash != "" {
		width, rows := m.inboxArea()
		if m.layoutInbox(width, rows).promptEndShown {
			m.inbox.readHash = approve.PromptHash
		}
	}
}

func (m *Model) inboxArea() (width, rows int) {
	lay := m.computeLayout()
	if m.inboxWide() {
		return m.inboxWidth(lay.mainInnerW), lay.paneInnerH - lay.headRows
	}
	return lay.mainInnerW, m.runsViewportRows(lay)
}

func (m *Model) inboxPage() int {
	_, rows := m.inboxArea()
	return maxInt(1, minInt(inboxPageLines, rows-1))
}

func (m *Model) handleInboxAction(action keyAction) tea.Cmd {
	runs := m.inboxRuns()
	run, ok := m.inboxRun()
	if !ok {
		return nil
	}
	move := func(delta int) {
		m.showInboxCard(runs[maxInt(0, minInt(m.inbox.index+delta, len(runs)-1))].ID)
	}
	scroll := func(delta int) {
		m.inbox.scroll = maxInt(0, m.inbox.scroll+delta)
		width, rows := m.inboxArea()
		m.inbox.scroll = minInt(m.inbox.scroll, m.layoutInbox(width, rows).maxScroll)
	}
	if action != actApprove {
		m.clearDesignArmed()
	}
	switch action {
	case actBack:
		m.inbox.focused = false
		m.reselectRun(run.ID)
	case actMoveDown:
		move(1)
	case actMoveUp:
		move(-1)
	case actScrollDown:
		scroll(1)
	case actScrollUp:
		scroll(-1)
	case actPageDown:
		scroll(m.inboxPage())
	case actPageUp:
		scroll(-m.inboxPage())
	case actApprove:
		return m.approveFromInbox(run)
	case actDeny:
		return m.answerFromInbox(run, model.ActionDeny)
	case actOpen:
		return m.primaryInboxAction(run)
	case actJumpToBlock:
		return m.jumpToRun(run)
	case actSendMessage:
		return m.openSendMessage(run)
	case actInfo:
		m.openRunDetail(run, "")
	case actResume:
		return m.resumeRun(run)
	case actClose:
		return m.requestClose(run)
	case actPalette:
		return m.openPalette()
	}
	return nil
}

func (m *Model) inboxJustChanged() bool {
	if time.Since(m.inbox.changedAt) >= inboxSettleTime {
		return false
	}
	m.setToast("This card just changed. Read it, then press the key again", true)
	return true
}

func (m *Model) clearDesignArmed() {
	m.inbox.designArmedRun = ""
	m.inbox.designArmedHash = ""
}

func (m *Model) approveFromInbox(run model.Run) tea.Cmd {
	if m.inboxJustChanged() {
		return nil
	}
	if designAct, ok := run.Action(model.ActionApproveDesign); ok {
		hash := designGateHash(run)
		if m.inbox.designArmedRun != run.ID || m.inbox.designArmedHash != hash {
			m.inbox.designArmedRun, m.inbox.designArmedHash = run.ID, hash
			m.setToast("Review the design summary, then "+m.approveAgain()+" to approve", false)
			return nil
		}
		m.clearDesignArmed()
		return m.runActionCmd(run, designAct)
	}
	act, ok := run.Action(model.ActionApprove)
	if ok && m.inbox.readHash != act.PromptHash {
		m.inbox.scroll += m.inboxPage()
		width, rows := m.inboxArea()
		m.inbox.scroll = minInt(m.inbox.scroll, m.layoutInbox(width, rows).maxScroll)
		m.setToast("Read the whole prompt first, then "+m.approveAgain(), false)
		return nil
	}
	return m.answerFromInbox(run, model.ActionApprove)
}

func (m *Model) answerFromInbox(run model.Run, kind model.RunActionKind) tea.Cmd {
	act, ok := run.Action(kind)
	if !ok {
		m.setToast(fmt.Sprintf("Nothing to %s for %s; jump to the agent instead", kind, formatRunIssueBadge(run)), true)
		return nil
	}
	if m.inboxJustChanged() {
		return nil
	}
	return m.runActionCmd(run, act)
}

func (m *Model) primaryInboxAction(run model.Run) tea.Cmd {
	act, ok := run.PendingAction()
	switch {
	case !ok, act.Kind == model.ActionApproveDesign:
		m.openRunDetail(run, "")
		return nil
	case act.Kind == model.ActionOpenBoard, act.Kind == model.ActionOpenReview:
		return m.runActionCmd(run, act)
	default:
		return m.jumpToRun(run)
	}
}

func (m *Model) jumpToRun(run model.Run) tea.Cmd {
	if !canFocusRun(run) {
		m.setToast(fmt.Sprintf("Run %s has no live Rex block (%s)", run.ID, run.Status), true)
		return nil
	}
	return m.focusRunCmd(run.ID)
}

func (m *Model) runActionCmd(run model.Run, act model.RunAction) tea.Cmd {
	if m.daemon == nil {
		m.setToast("Daemon client unavailable", true)
		return nil
	}
	if m.inbox.sending[run.ID] {
		return nil
	}
	if m.inbox.sending == nil {
		m.inbox.sending = make(map[string]bool)
	}
	if m.inbox.sendingSeq == nil {
		m.inbox.sendingSeq = make(map[string]int)
	}
	if m.inbox.cancels == nil {
		m.inbox.cancels = make(map[string]context.CancelFunc)
	}
	if cancel := m.inbox.cancels[run.ID]; cancel != nil {
		cancel()
	}
	m.inbox.sendingSeq[run.ID]++
	seq := m.inbox.sendingSeq[run.ID]
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeoutQuick)
	m.inbox.cancels[run.ID] = cancel
	m.inbox.sending[run.ID] = true
	api := m.daemon
	params := ipc.RunActionParams{ID: run.ID, Kind: act.Kind, PromptHash: act.PromptHash, ViewerBlock: m.viewerBlock}
	return func() tea.Msg {
		defer cancel()
		res, err := api.RunAction(ctx, params)
		return runActedMsg{runID: params.ID, kind: params.Kind, res: res, err: err, seq: seq}
	}
}

func (m *Model) handleRunActedMsg(msg runActedMsg) (tea.Model, tea.Cmd) {
	if msg.seq != 0 && m.inbox.sendingSeq[msg.runID] != msg.seq {
		return m, nil
	}
	delete(m.inbox.sending, msg.runID)
	delete(m.inbox.sendingSeq, msg.runID)
	if cancel := m.inbox.cancels[msg.runID]; cancel != nil {
		cancel()
		delete(m.inbox.cancels, msg.runID)
	}
	m.clearDesignArmed()
	label := msg.runID
	if run, ok := m.findRunByID(msg.runID); ok {
		label = formatRunIssueBadge(run)
	}
	if msg.err != nil {
		m.setToast(fmt.Sprintf("%s · %s: %v", label, msg.kind, msg.err), true)
		return m, m.fetchSnapshotCmd()
	}
	m.setToast(label+" · "+msg.res.Message, false)
	cmds := []tea.Cmd{m.fetchSnapshotCmd()}
	if msg.res.URL != "" {
		cmds = append(cmds, m.openURLCmd(msg.res.URL))
	}
	return m, tea.Batch(cmds...)
}

func (m *Model) approveAgain() string {
	if key := m.keys.first(ctxInbox, actApprove); key != "" {
		return "press " + keyText(key) + " again"
	}
	return "approve again"
}

func (m *Model) inboxCaps(run model.Run) []string {
	st := m.styles
	t := m.forRun(run)
	caps := make([]string, 0, 8)
	for _, id := range []commandID{cmdRunApprove, cmdRunDeny, cmdRunBoard, cmdRunJump, cmdRunSend, cmdRunDetails, cmdRunResume, cmdRunClose} {
		caps = append(caps, m.capForCommand(id, t, st.detailValue))
	}
	return caps
}

func (m *Model) inboxTitle() string {
	st := m.styles
	title := st.groupStyle(groupNeedsYou).Bold(true).Render("NEEDS YOU") + st.syncTag.Render(fmt.Sprintf(" %d", len(m.inboxRuns())))
	id := cmdNeedsYou
	if m.inboxFocused() {
		id = cmdBack
	}
	return joinCaps(title, m.capForCommand(id, m.app(), st.detailValue))
}

func wrapVerbatim(text string, width int) []string {
	if width <= 0 {
		return []string{""}
	}
	var out []string
	for _, line := range strings.Split(text, "\n") {
		for {
			cut := verbatimCut(line, width)
			if cut == len(line) {
				break
			}
			out = append(out, line[:cut])
			line = line[cut:]
		}
		out = append(out, line)
	}
	return out
}

func verbatimCut(line string, width int) int {
	w, afterSpace, inWord := 0, 0, false
	for i, r := range line {
		if r == ' ' {
			if inWord {
				afterSpace = i + 1
			}
		} else {
			inWord = true
		}
		w += lipgloss.Width(string(r))
		if w <= width {
			continue
		}
		if afterSpace > 0 && afterSpace <= i {
			return afterSpace
		}
		if i == 0 {
			return utf8.RuneLen(r)
		}
		return i
	}
	return len(line)
}

type inboxCard struct {
	lines     []string
	promptEnd int
}

func (m *Model) buildInboxCard(run model.Run, width int, selected, full bool, now time.Time) inboxCard {
	st := m.styles
	focused := selected && m.inboxFocused()
	bar := "  "
	if selected {
		bar = st.dividerMuted.Render("▎") + " "
		if focused {
			bar = st.sectionLabel.Render("▎") + " "
		}
	}
	inner := maxInt(1, width-2)
	card := inboxCard{promptEnd: -1}
	add := func(line string) {
		card.lines = append(card.lines, lipgloss.NewStyle().MaxWidth(width).MaxHeight(1).Render(bar+line))
	}

	statusGlyph, statusStyle := runStatusGlyphParts(st, run, m.spinner.View())
	head := []textSeg{{statusGlyph + " ", statusStyle}, runSourceMark(run, st), {formatRunIssueBadge(run), st.badgeIssue}}
	if label := waitingLabel(run); label != "" {
		head = append(head, textSeg{" · " + label, st.tinted(st.theme.Peach)})
	}
	add(renderSplitLine(head, []textSeg{{sinceText(run.WaitingSince(), now), st.rowMuted}}, inner, nil))

	meta := m.agentMetaVariants(run)[0]
	if m.inOverview() {
		meta = strings.TrimSuffix(run.Project+" · "+meta, " · ")
	}
	add("  " + st.rowMuted.Render(truncateText(meta, inner-2)))

	approve, hasPrompt := run.Action(model.ActionApprove)
	designPending := false
	if hasPrompt {
		m.addPromptBox(&card, add, approve.Prompt, inner, full)
	} else {
		note := agentMessage(run, groupNeedsYou)
		if act, ok := run.PendingAction(); ok {
			if act.Kind == model.ActionApproveDesign {
				designPending = true
			}
			if act.Note != "" {
				note += " · " + act.Note
			}
		}
		lines := wrapText(note, maxInt(1, inner-2))
		if !full && len(lines) > inboxPreviewLines {
			lines = append(lines[:inboxPreviewLines-1], truncateText(strings.Join(lines[inboxPreviewLines-1:], " "), inner-2))
		}
		noteStyle := st.tinted(st.theme.Yellow)
		if run.Status == model.RunFailed || run.WasInterrupted() {
			noteStyle = st.errorLine
		}
		for _, line := range lines {
			add("  " + noteStyle.Render(line))
		}
		if designPending {
			m.addDesignPreview(add, run, inner, full)
		}
	}
	switch {
	case m.inbox.sending[run.ID]:
		add("  " + st.syncTag.Render("sending..."))
	case m.runPendingLabel(run.ID) != "":
		add("  " + st.syncTag.Render("⠋ "+m.runPendingLabel(run.ID)))
	case focused:
		for _, line := range flowCaps(m.inboxCaps(run), inner-2) {
			add("  " + line)
		}
	}
	return card
}

func (m *Model) addPromptBox(card *inboxCard, add func(string), prompt string, inner int, full bool) {
	st := m.styles
	boxW := maxInt(6, inner-2)
	textW := boxW - 4
	lines := wrapVerbatim(prompt, textW)
	hidden := 0
	if !full && len(lines) > inboxPreviewLines+1 {
		hidden = len(lines) - inboxPreviewLines
		lines = lines[:inboxPreviewLines]
	}
	edge := st.dividerMuted
	add("  " + edge.Render("┌"+strings.Repeat("─", boxW-2)+"┐"))
	for i, line := range lines {
		style := st.detailValue
		if i == 0 {
			style = st.previewTitle
		}
		pad := strings.Repeat(" ", maxInt(0, textW-lipgloss.Width(line)))
		add("  " + edge.Render("│ ") + style.Render(line) + pad + edge.Render(" │"))
	}
	if hidden > 0 {
		more := truncateText(fmt.Sprintf("… %d more lines", hidden), textW)
		add("  " + edge.Render("│ ") + st.syncTag.Render(more) + strings.Repeat(" ", maxInt(0, textW-lipgloss.Width(more))) + edge.Render(" │"))
	} else {
		card.promptEnd = len(card.lines) - 1
	}
	add("  " + edge.Render("└"+strings.Repeat("─", boxW-2)+"┘"))
}

func (m *Model) addDesignPreview(add func(string), run model.Run, inner int, full bool) {
	st := m.styles
	summary := runDesignSummary(run)
	textW := maxInt(1, inner-4)
	if summary != "" {
		add("  " + st.sectionLabel.Render("design summary"))
		lines := wrapText(summary, textW)
		if !full && len(lines) > inboxPreviewLines {
			lines = append(lines[:inboxPreviewLines-1], truncateText(strings.Join(lines[inboxPreviewLines-1:], " "), textW))
		}
		for _, line := range lines {
			add("  " + st.detailValue.Render(line))
		}
	} else {
		add("  " + st.overlayMuted.Render("design summary is in the run artifacts"))
	}
	if boardURL := runDesignBoardURL(run); boardURL != "" {
		add("  " + st.overlayAuto.Render("board: "))
		for _, line := range wrapVerbatim(boardURL, maxInt(1, inner-9)) {
			add("    " + st.overlayAuto.Render(line))
		}
	}
}

type inboxLayout struct {
	lines          []string
	promptEndShown bool
	maxScroll      int
}

type inboxStack struct {
	lines                 []string
	start, end, promptEnd int
}

func (m *Model) stackInboxCards(width int, allFull bool) inboxStack {
	now := time.Now()
	var lines []string
	start, end, promptEnd := 0, 0, -1
	for _, run := range m.inboxRuns() {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		selected := run.ID == m.inbox.runID
		card := m.buildInboxCard(run, width, selected, selected || allFull, now)
		if selected {
			start, end = len(lines), len(lines)+len(card.lines)
			if card.promptEnd >= 0 {
				promptEnd = start + card.promptEnd
			}
		}
		lines = append(lines, card.lines...)
	}
	return inboxStack{lines: lines, start: start, end: end, promptEnd: promptEnd}
}

func (m *Model) layoutInbox(width, rows int) inboxLayout {
	stack := m.stackInboxCards(width, true)
	if len(stack.lines) > rows {
		stack = m.stackInboxCards(width, false)
	}
	lines, start, end, promptEnd := stack.lines, stack.start, stack.end, stack.promptEnd
	height := end - start
	maxScroll := maxInt(0, height-(rows-1))
	offset := 0
	switch {
	case height > rows:
		offset = start + minInt(m.inbox.scroll, maxScroll)
	case end > rows:
		offset = end - rows
	}
	if height <= rows {
		maxScroll = 0
	}
	shown := lines[offset:minInt(len(lines), offset+rows)]
	out := inboxLayout{lines: append([]string(nil), shown...), maxScroll: maxScroll}
	last := offset + len(shown)
	if height > rows {
		last--
		hint := fmt.Sprintf("  ↕ %d%%", minInt(100, (m.inbox.scroll*100)/maxInt(1, maxScroll)))
		out.lines[len(out.lines)-1] = m.styles.syncTag.Render(truncateText(hint, width))
	}
	out.promptEndShown = promptEnd >= offset && promptEnd < last
	return out
}

func (m *Model) renderInbox(width, rows int) []string {
	return m.layoutInbox(width, rows).lines
}

func (m *Model) joinInbox(lines []string, width, inboxW, headRows int) {
	st := m.styles
	bar, div := st.dividerMuted, st.dividerMuted
	if m.inboxFocused() {
		div = st.dividerActive
	}
	title := renderTopRightHeader(st, m.inboxTitle(), inboxW, m.version, m.updateAvailable())
	head := []string{"", title, div.Render(strings.Repeat("─", inboxW))}
	right := slices.Concat(head[len(head)-headRows:], m.renderInbox(inboxW, len(lines)-headRows))
	for i := range lines {
		pad := strings.Repeat(" ", maxInt(0, width-lipgloss.Width(lines[i])))
		sep, cell := bar.Render(" │ "), ""
		if i == headRows-1 {
			sep = bar.Render("─┼─")
		}
		if i < len(right) {
			cell = right[i]
		}
		lines[i] += pad + sep + cell
	}
}

const (
	designSummaryFileName = "design-summary.md"
	designSummaryMaxBytes = 32 << 10
)

func runDesignSummary(run model.Run) string {
	dir := strings.TrimSpace(run.ArtifactDir)
	if dir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(dir, designSummaryFileName))
	if err != nil {
		return ""
	}
	if len(data) > designSummaryMaxBytes {
		data = data[:designSummaryMaxBytes]
	}
	return strings.TrimSpace(approval.Sanitize(strings.ReplaceAll(string(data), "\r\n", "\n")))
}

func runDesignBoardURL(run model.Run) string {
	if act, ok := run.Action(model.ActionOpenBoard); ok {
		return strings.TrimSpace(act.URL)
	}
	return ""
}

func designGateHash(run model.Run) string {
	sum := sha256.Sum256([]byte(runDesignSummary(run) + "\x00" + runDesignBoardURL(run)))
	return hex.EncodeToString(sum[:])
}
