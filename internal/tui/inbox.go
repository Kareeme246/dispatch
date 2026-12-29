package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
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
	if run, ok := m.selectedRun(); ok && run.NeedsUser() {
		m.selectInboxRun(run.ID)
	}
	m.syncInbox(true)
}

func (m *Model) jumpToInbox() tea.Cmd {
	m.closeFocusView()
	cmd := m.selectMainTab(tabAgents)
	m.focusInbox()
	return cmd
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
	if m.inboxFocused() && approve.PromptHash != "" {
		width, rows := m.inboxArea()
		if m.layoutInbox(width, rows).promptEndShown {
			m.inbox.readHash = approve.PromptHash
		}
	}
}

func (m *Model) inboxArea() (width, rows int) {
	lay := m.computeLayout()
	if m.inboxWide() {
		return m.inboxWidth(lay.mainInnerW), lay.paneInnerH - 2
	}
	return lay.mainInnerW, lay.paneInnerH - 2
}

func (m *Model) handleInboxKey(key string) (bool, tea.Cmd) {
	runs := m.inboxRuns()
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		if n := int(key[0] - '1'); n < len(runs) {
			m.inbox.runID, m.inbox.index = runs[n].ID, n
			m.inbox.hash = ""
			m.syncInbox(true)
		}
		return true, nil
	}
	run, ok := m.inboxRun()
	if !ok {
		return false, nil
	}
	move := func(delta int) {
		next := maxInt(0, minInt(m.inbox.index+delta, len(runs)-1))
		if next != m.inbox.index {
			m.inbox.runID, m.inbox.index, m.inbox.hash = runs[next].ID, next, ""
			m.syncInbox(true)
		}
	}
	scroll := func(delta int) {
		m.inbox.scroll = maxInt(0, m.inbox.scroll+delta)
		width, rows := m.inboxArea()
		m.inbox.scroll = minInt(m.inbox.scroll, m.layoutInbox(width, rows).maxScroll)
	}
	action := m.keys.action(ctxInbox, key)
	if action != actApprove {
		m.clearDesignArmed()
	}
	switch action {
	case actBack:
		m.inbox.focused = false
	case actMoveDown:
		move(1)
	case actMoveUp:
		move(-1)
	case actScrollDown:
		scroll(1)
	case actScrollUp:
		scroll(-1)
	case actPageDown:
		scroll(inboxPageLines)
	case actPageUp:
		scroll(-inboxPageLines)
	case actApprove:
		return true, m.approveFromInbox(run)
	case actDeny:
		return true, m.answerFromInbox(run, model.ActionDeny)
	case actOpen:
		return true, m.primaryInboxAction(run)
	case actJumpToBlock:
		return true, m.jumpToRun(run)
	case actInfo:
		m.openRunDetail(run, "")
	case actResume:
		return true, m.resumeRun(run)
	case actClose:
		return true, m.requestClose(run)
	default:
		return false, nil
	}
	return true, nil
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
			key := m.inboxKey(actApprove)
			if key == "" {
				key = "a"
			}
			m.setToast("Review the design summary, then press "+key+" again to approve", false)
			return nil
		}
		m.clearDesignArmed()
		return m.runActionCmd(run, designAct)
	}
	act, ok := run.Action(model.ActionApprove)
	if ok && m.inbox.readHash != act.PromptHash {
		m.inbox.scroll += inboxPageLines
		width, rows := m.inboxArea()
		m.inbox.scroll = minInt(m.inbox.scroll, m.layoutInbox(width, rows).maxScroll)
		m.setToast("Read the whole prompt first, then press "+m.inboxKey(actApprove)+" again", false)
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

func (m *Model) inboxKey(action keyAction) string {
	if keys := m.keys.keysFor(ctxInbox, action); len(keys) > 0 {
		return displayKey(keys[0])
	}
	return ""
}

func (m *Model) inboxFooterHints() string {
	hints := []string{m.keys.hint(ctxInbox, actBack, "back"), m.keys.pairHint(ctxInbox, actMoveDown, actMoveUp, "cards")}
	if run, ok := m.inboxRun(); ok {
		for _, chip := range inboxChips(run) {
			hints = append(hints, m.keys.hint(ctxInbox, chip.action, chip.label))
		}
	}
	hints = append(hints, m.keys.hint(ctxMain, actMessages, "messages"), m.keys.hint(ctxMain, actHelp, "keys"))
	return joinHints(hints...)
}

type actionChip struct {
	action keyAction
	label  string
}

func inboxChips(run model.Run) []actionChip {
	var chips []actionChip
	for _, act := range run.AvailableActions() {
		switch act.Kind {
		case model.ActionApprove, model.ActionApproveDesign:
			chips = append(chips, actionChip{actApprove, act.Label})
		case model.ActionDeny:
			chips = append(chips, actionChip{actDeny, act.Label})
		case model.ActionOpenBoard, model.ActionOpenReview:
			if first, _ := run.PendingAction(); first.Kind == act.Kind {
				chips = append(chips, actionChip{actOpen, act.Label})
			}
		}
	}
	if canFocusRun(run) {
		chips = append(chips, actionChip{actJumpToBlock, "jump"})
	}
	if !run.Status.IsActive() && run.HasWorkspace() {
		chips = append(chips, actionChip{actResume, "resume"})
	}
	if !run.Status.IsActive() || run.Status == model.RunDisconnected {
		chips = append(chips, actionChip{actClose, "close"})
	}
	return append(chips, actionChip{actInfo, "info"})
}

func (m *Model) renderChips(ctx keyContext, chips []actionChip, width int) []string {
	st := m.styles
	var lines []string
	cur, curW := "", 0
	for _, chip := range chips {
		keys := m.keys.keysFor(ctx, chip.action)
		if len(keys) == 0 {
			continue
		}
		key := displayKey(keys[0])
		w := lipgloss.Width(key) + 1 + lipgloss.Width(chip.label)
		if cur != "" && curW+3+w > width {
			lines = append(lines, cur)
			cur, curW = "", 0
		}
		if cur != "" {
			cur += "   "
			curW += 3
		}
		cur += st.detailAccentVal.Render(key) + " " + st.detailValue.Render(chip.label)
		curW += w
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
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

func (m *Model) buildInboxCard(run model.Run, number, width int, selected, full bool, now time.Time) inboxCard {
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

	num := " "
	if number <= 9 {
		num = fmt.Sprint(number)
	}
	statusGlyph, statusStyle := runStatusGlyphParts(st, run, m.spinner.View())
	head := []textSeg{{statusGlyph + " ", statusStyle}, {num + " ", st.syncTag}, runSourceMark(run, st), {formatRunIssueBadge(run), st.badgeIssue}}
	if label := waitingLabel(run); label != "" {
		head = append(head, textSeg{" · " + label, st.tinted(st.theme.Peach)})
	}
	add(renderSplitLine(head, []textSeg{{sinceText(run.WaitingSince(), now), st.rowMuted}}, inner, nil))

	meta := m.agentMetaVariants(run)[0]
	if m.inOverview() || !m.filterAgentsByProject {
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
		for _, line := range m.renderChips(ctxInbox, inboxChips(run), inner-2) {
			add("  " + line)
		}
	case selected:
		add("  " + st.syncTag.Render(m.keys.hint(ctxMain, actFocusInbox, "to answer")))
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
	for i, run := range m.inboxRuns() {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		selected := run.ID == m.inbox.runID
		card := m.buildInboxCard(run, i+1, width, selected, selected || allFull, now)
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
		hint := fmt.Sprintf("  ↕ %d%% · %s/%s scroll", minInt(100, (m.inbox.scroll*100)/maxInt(1, maxScroll)), m.inboxKey(actScrollDown), m.inboxKey(actScrollUp))
		out.lines[len(out.lines)-1] = m.styles.syncTag.Render(truncateText(hint, width))
	}
	out.promptEndShown = promptEnd >= 0 && promptEnd < last
	return out
}

func (m *Model) renderInbox(width, rows int) []string {
	return m.layoutInbox(width, rows).lines
}

func (m *Model) joinInbox(lines []string, width, inboxW int) {
	st := m.styles
	bar, div := st.dividerMuted, st.dividerMuted
	if m.inboxFocused() {
		div = st.dividerActive
	}
	title := st.groupStyle(groupNeedsYou).Bold(true).Render("NEEDS YOU") + st.syncTag.Render(fmt.Sprintf(" %d", len(m.inboxRuns())))
	title = renderTopRightHeader(st, title, inboxW, m.version)
	right := append([]string{title, div.Render(strings.Repeat("─", inboxW))}, m.renderInbox(inboxW, len(lines)-2)...)
	for i := range lines {
		pad := strings.Repeat(" ", maxInt(0, width-lipgloss.Width(lines[i])))
		sep, cell := bar.Render(" │ "), ""
		if i == 1 {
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
