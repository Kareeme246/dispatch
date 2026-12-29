package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
)

const detailIndentWidth = 2

type runDetailView struct {
	hosts     []model.HostMetrics
	run       model.Run
	extraErr  string
	showDebug bool
	scroll    int
	overflow  bool
}

type styledPart struct {
	plain    string
	rendered string
	width    int
	style    lipgloss.Style
}

func makeStyledPart(text string, style lipgloss.Style) styledPart {
	return styledPart{
		plain:    text,
		rendered: style.Render(text),
		width:    lipgloss.Width(text),
		style:    style,
	}
}

func newRunDetailView(run model.Run, _ *store.Store, extraErr string) *runDetailView {
	return &runDetailView{
		run:      run,
		extraErr: strings.TrimSpace(extraErr),
	}
}

func (m *Model) openRunDetail(run model.Run, extraErr string) {
	m.closeFocusView()
	m.runDetail = newRunDetailView(run, m.store, extraErr)
	m.runDetail.hosts = m.hosts
	m.activePane = paneMain
}

func (m *Model) syncRunDetail() {
	if m.runDetail == nil {
		return
	}
	m.runDetail.hosts = m.hosts
	runID := m.runDetail.run.ID
	if run, ok := m.findRunByID(runID); ok {
		m.runDetail.run = run
		return
	}
	m.runDetail = nil
	m.setToast("Run "+runID+" no longer exists", false)
}

func (m *Model) syncRunDetailRun(run model.Run) {
	if m.runDetail == nil || m.runDetail.run.ID != run.ID {
		return
	}
	m.runDetail.run = run
	m.runDetail.hosts = m.hosts
}

func (m *runDetailView) canResume() bool {
	return m.run.HasWorkspace() && !m.run.Status.IsActive() && m.run.Status != model.RunQueued
}

func (m *runDetailView) canFocus() bool {
	return canFocusRun(m.run)
}

func (m *runDetailView) canOpenPR() bool {
	return strings.TrimSpace(m.run.PRURL) != ""
}

func (m *Model) handleRunDetailAction(action keyAction) (tea.Model, tea.Cmd) {
	run := m.runDetail.run
	switch action {
	case actBack:
		m.runDetail = nil
		m.clampAgentCursor()
	case actToggleDebug:
		m.runDetail.showDebug = !m.runDetail.showDebug
	case actSuspend:
		if m.runDetail.canSuspend() {
			m.runDetail = nil
			return m, m.suspendRun(run)
		}
		m.setToast(fmt.Sprintf("Run %s (%s) cannot be suspended", run.ID, run.Status), true)
	case actResume:
		if m.runDetail.canResume() {
			m.runDetail = nil
			return m, m.resumeRun(run)
		}
		m.setToast(resumeUnavailableMessage(run), true)
	case actClose:
		m.runDetail = nil
		return m, m.requestClose(run)
	case actJumpToBlock:
		if m.runDetail.canFocus() {
			m.runDetail = nil
			return m, m.focusRunCmd(run.ID)
		}
		m.setToast(fmt.Sprintf("Run %s has no live Rex block (%s)", run.ID, run.Status), true)
	case actStartReview:
		return m, m.startReviewRun(run)
	case actOpenBrowser:
		if m.runDetail.canOpenPR() {
			return m, openExternalURLCmd(run.PRURL)
		}
		m.setToast(fmt.Sprintf("Run %s has no PR link to open", run.ID), true)
	case actOpen:
		return m, m.primaryDetailAction(run)
	case actCopyError:
		return m, m.copyRunError()
	case actMessages:
		m.openMessages()
	case actSettings:
		return m, m.openSettings()
	}
	return m, nil
}

func (m *runDetailView) hasErrorSection() bool {
	if m.extraErr != "" || strings.TrimSpace(m.run.ErrorMsg) != "" || m.run.WasInterrupted() || m.run.Status == model.RunDisconnected || hasNonZeroExitCode(m.run) {
		return true
	}
	return m.run.Status == model.RunFailed && strings.TrimSpace(m.run.StatusMsg) != ""
}

func (m *runDetailView) renderHeader(st styles, innerWidth int, spinnerFrame string, hasErr bool) []string {
	badgeText := formatRunIssueBadge(m.run)
	statusText := statusGlyph(m.run.Status, spinnerFrame) + " " + m.run.Status.Label()
	if m.run.Status == model.RunQueued && m.run.Priority != "" {
		statusText += " " + m.run.Priority.Badge()
	}
	statusPill := st.detailStatusBadge(m.run.Status).Render(statusText)
	statusW := lipgloss.Width(statusPill)

	issuePill := st.detailIssuePill.Render(badgeText)
	left := issuePill
	if proj := strings.TrimSpace(m.run.Project); proj != "" {
		projBudget := innerWidth - lipgloss.Width(issuePill) - statusW - 5
		if projBudget >= 4 {
			left += " " + st.detailProjectPill.Render(truncateText(proj, projBudget))
		} else {
			left += " " + st.detailProjectPill.Render(truncateText(proj, maxInt(4, innerWidth-lipgloss.Width(issuePill)-3)))
		}
	}

	var headerLines []string
	leftW := lipgloss.Width(left)
	if leftW+2+statusW <= innerWidth {
		gap := strings.Repeat(" ", innerWidth-leftW-statusW)
		headerLines = append(headerLines, left+gap+statusPill)
	} else {
		headerLines = append(headerLines, left, statusPill)
	}

	if title := strings.TrimSpace(m.run.IssueTitle); title != "" {
		for _, tl := range wrapText(title, innerWidth) {
			headerLines = append(headerLines, st.previewTitle.Render(tl))
		}
	}

	headerLines = append(headerLines, m.renderStatusLines(st, innerWidth, hasErr)...)
	headerLines = append(headerLines, st.dividerMuted.Render(strings.Repeat("─", innerWidth)))
	return headerLines
}

func (m *runDetailView) renderDesignSection(st styles, innerWidth int) []string {
	_, approveDesign := m.run.Action(model.ActionApproveDesign)
	summary := runDesignSummary(m.run)
	boardURL := runDesignBoardURL(m.run)
	if !approveDesign && summary == "" && boardURL == "" {
		return nil
	}
	indent := strings.Repeat(" ", detailIndentWidth)
	out := []string{st.sectionLabel.Render("◆ DESIGN")}
	if summary != "" {
		for _, line := range wrapText(summary, maxInt(10, innerWidth-detailIndentWidth)) {
			out = append(out, indent+st.detailValue.Render(line))
		}
	} else if approveDesign {
		out = append(out, indent+st.detailMutedVal.Render("design-summary.md is not available on this machine"))
	}
	if boardURL != "" {
		appendIndentedField(&out, st.detailLabel, st.detailAccentVal, innerWidth, "Board", boardURL)
	}
	return out
}

func (m *runDetailView) renderIssuesSection(st styles, innerWidth int) []string {
	if !m.run.IsMultiIssue() {
		return nil
	}
	all := m.run.AllIssues()
	out := make([]string, 0, len(all)+1)
	out = append(out, st.sectionLabel.Render(fmt.Sprintf("◆ ISSUES (%d)", len(all))))
	indent := strings.Repeat(" ", detailIndentWidth)
	for _, it := range all {
		badge := formatIssueBadge(it.Source, it.ID)
		srcTag := formatIssueSourceTag(it.Source)
		leadPlain := indent + badge + " " + srcTag
		leadStyled := indent + st.badgeIssue.Render(badge) + " " + st.rowMuted.Render(srcTag)
		title := strings.TrimSpace(it.Title)
		if title == "" {
			out = append(out, lipgloss.NewStyle().MaxWidth(innerWidth).MaxHeight(1).Render(leadStyled))
			continue
		}
		budget := maxInt(8, innerWidth-lipgloss.Width(leadPlain)-2)
		wrapped := wrapText(title, budget)
		contIndent := strings.Repeat(" ", minInt(innerWidth-budget, lipgloss.Width(leadPlain)+2))
		for i, line := range wrapped {
			if i == 0 {
				out = append(out, lipgloss.NewStyle().MaxWidth(innerWidth).MaxHeight(1).Render(leadStyled+"  "+st.detailValue.Render(line)))
			} else {
				out = append(out, lipgloss.NewStyle().MaxWidth(innerWidth).MaxHeight(1).Render(contIndent+st.detailValue.Render(line)))
			}
		}
	}
	return out
}

func (m *runDetailView) renderExecutionSection(st styles, innerWidth int, now time.Time) []string {
	valBudget := detailValueBudget(innerWidth)
	rows := make([]string, 0, 10)

	if parts := m.taskParts(st); len(parts) > 0 {
		appendStyledPartsField(&rows, st, innerWidth, "Task", parts)
	}
	if parts := m.harnessParts(st); len(parts) > 0 {
		appendStyledPartsField(&rows, st, innerWidth, "Harness", parts)
	}
	if parts := m.hostParts(st, valBudget); len(parts) > 0 {
		appendStyledPartsField(&rows, st, innerWidth, "Host", parts)
	}
	if m.run.Sandboxed() {
		appendIndentedField(&rows, st.detailLabel, st.detailValue, innerWidth, "Sandbox", sandboxText(m.run))
		if blocked := blockedText(m.run); blocked != "" {
			appendIndentedField(&rows, st.detailLabel, st.detailMutedVal, innerWidth, "Blocked", blocked)
		}
	}
	if parts := m.priorityParts(st); len(parts) > 0 {
		appendStyledPartsField(&rows, st, innerWidth, "Priority", parts)
	}
	if parts := formatRunTiming(st, m.run, now); len(parts) > 0 {
		appendStyledPartsField(&rows, st, innerWidth, "Timing", parts)
	}
	if len(rows) == 0 {
		return nil
	}
	out := make([]string, 0, len(rows)+1)
	out = append(out, st.sectionLabel.Render("◆ EXECUTION"))
	out = append(out, rows...)
	return out
}

func (m *runDetailView) renderDeliverySection(st styles, innerWidth int) []string {
	rows := make([]string, 0, 6)
	if chosen := m.run.Delivery(); chosen.Review != "" {
		appendIndentedField(&rows, st.detailLabel, st.detailValue, innerWidth, "Review", chosen.Review)
		appendIndentedField(&rows, st.detailLabel, st.detailValue, innerWidth, "Merge", mergeSummary(chosen.Merge))
	}
	if branch := strings.TrimSpace(m.run.Branch); branch != "" {
		appendIndentedField(&rows, st.detailLabel, st.detailAccentVal, innerWidth, "Branch", branch)
	}
	if m.run.PRNumber > 0 || strings.TrimSpace(m.run.PRURL) != "" {
		m.appendPRField(&rows, st, innerWidth)
	}
	if len(rows) == 0 {
		return nil
	}
	out := make([]string, 0, len(rows)+1)
	out = append(out, st.sectionLabel.Render("⎇ DELIVERY"))
	out = append(out, rows...)
	return out
}

func (m *runDetailView) appendPRField(body *[]string, st styles, width int) {
	prefix := st.detailLabel.Render(formatIndentedLabel("PR"))
	indent := strings.Repeat(" ", detailLabelWidth+1)
	valBudget := detailValueBudget(width)

	var lead string
	leadW := 0
	if m.run.PRNumber > 0 {
		prStyle := st.prStateStyle(m.run.PRState)
		stateText := prStateLabel(m.run.PRState)
		raw := fmt.Sprintf("#%d", m.run.PRNumber)
		if stateText != "" {
			raw += " " + stateText
		}
		lead = prStyle.Render(raw)
		leadW = lipgloss.Width(raw)
	}

	prURL := strings.TrimSpace(m.run.PRURL)
	if prURL == "" {
		if lead != "" {
			*body = append(*body, prefix+" "+lead)
		}
		return
	}

	linkBudget := maxInt(10, valBudget-2)
	if lead != "" {
		inlineBudget := valBudget - leadW - 3
		shortURL := shortDisplayURL(prURL)
		if inlineBudget >= lipgloss.Width(shortURL)+2 {
			link := renderHyperlink(st, prURL, "↗ "+shortURL)
			*body = append(*body, prefix+" "+lead+st.rowMuted.Render(" · ")+link)
			return
		}
		*body = append(*body, prefix+" "+lead)
		link := renderHyperlink(st, prURL, "↗ "+truncateText(shortURL, linkBudget))
		*body = append(*body, indent+link)
		return
	}

	link := renderHyperlink(st, prURL, "↗ "+truncateText(shortDisplayURL(prURL), linkBudget))
	*body = append(*body, prefix+" "+link)
}

func prStateLabel(state string) string {
	trimmed := strings.TrimSpace(state)
	switch strings.ToLower(trimmed) {
	case "merged":
		return "✓ merged"
	case "open":
		return "● open"
	case "closed":
		return "✗ closed"
	case "":
		return ""
	default:
		return trimmed
	}
}

func (m *runDetailView) renderDebugSection(st styles, km keyMap, innerWidth int) []string {
	toggleKey := "v"
	if keys := km.keysFor(ctxDetail, actToggleDebug); len(keys) > 0 {
		toggleKey = displayKey(keys[0])
	}
	if !m.showDebug {
		return []string{
			st.rowMuted.Render("▸ Debug details") + st.syncTag.Render(" (press "+toggleKey+" to show)"),
		}
	}

	lines := []string{
		st.detailLabel.Render("▾ Debug details") + st.syncTag.Render(" (press "+toggleKey+" to hide)"),
	}
	appendDebug := func(label string, val string) {
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		appendIndentedField(&lines, st.detailDebugLabel, st.detailDebugValue, innerWidth, label, val)
	}

	appendDebug("Run ID", m.run.ID)
	appendDebug("Session ID", m.run.HarnessSessionID)
	if req := strings.TrimSpace(m.run.RequestedHost); req != "" {
		appendDebug("Requested", model.HostDisplayName(req, m.hosts))
	}
	if m.run.HasWorkspace() {
		appendDebug(workspaceTitle(m.run), shortenHome(m.run.WorkspaceLabel()))
	}
	if runDir := strings.TrimSpace(m.run.RunDir); runDir != "" {
		appendDebug("Debug Log", shortenHome(debuglog.RunLogPath(runDir)))
		appendDebug("Run Dir", shortenHome(runDir))
	}
	if artDir := strings.TrimSpace(m.run.ArtifactDir); artDir != "" {
		appendDebug("Artifacts", shortenHome(artDir))
	}
	appendDebug("Rex", formatRexDebugSummary(m.run))
	appendDebug("Review Block", m.run.ReviewBlockID)
	appendDebug("Stop Reason", m.run.StopReason)
	if outPath := runLastOutputPath(m.run.RunDir); outPath != "" {
		appendDebug("Last Output", shortenHome(outPath))
	}
	appendDebug("Idempotency", m.run.IdempotencyKey)

	return lines
}

func formatRexDebugSummary(run model.Run) string {
	parts := make([]string, 0, 4)
	if s := strings.TrimSpace(run.RexSessionID); s != "" {
		parts = append(parts, s)
	}
	if w := strings.TrimSpace(run.RexWindowID); w != "" {
		parts = append(parts, "win:"+w)
	}
	if b := strings.TrimSpace(run.RexBlockID); b != "" {
		parts = append(parts, b)
	}
	if h := strings.TrimSpace(run.RexHost); h != "" {
		parts = append(parts, "host:"+h)
	}
	if len(parts) == 0 {
		return "(no active Rex session)"
	}
	return strings.Join(parts, " · ")
}

func (m *runDetailView) taskParts(st styles) []styledPart {
	parts := make([]styledPart, 0, 3)
	if task := strings.TrimSpace(string(m.run.Task)); task != "" {
		parts = append(parts, makeStyledPart(task, st.previewTitle))
	}
	if hook := strings.TrimSpace(m.run.DesignHook); hook != "" {
		parts = append(parts, makeStyledPart("design:"+hook, st.detailTag))
	}
	return parts
}

func (m *runDetailView) harnessParts(st styles) []styledPart {
	h := strings.TrimSpace(m.run.Harness)
	modelName := strings.TrimSpace(m.run.Model)
	effort := strings.TrimSpace(m.run.Effort)
	subagents := strings.TrimSpace(string(m.run.Subagents))
	if h == "" && modelName == "" && effort == "" && (subagents == "" || subagents == string(model.SubagentsNone)) {
		return nil
	}

	parts := make([]styledPart, 0, 4)
	if h != "" {
		parts = append(parts, makeStyledPart(h, st.detailAccentVal))
	}
	if modelName != "" {
		parts = append(parts, makeStyledPart(modelName, st.detailValue))
	} else if h != "" {
		parts = append(parts, makeStyledPart("default", st.rowMuted))
	}
	if effort != "" {
		parts = append(parts, makeStyledPart("effort:"+effort, st.detailTag))
	}
	if subagents != "" && subagents != string(model.SubagentsNone) {
		parts = append(parts, makeStyledPart("subagents:"+subagents, st.badgeIssue))
	}
	return parts
}

func (m *runDetailView) hostParts(st styles, valBudget int) []styledPart {
	assigned := strings.TrimSpace(m.run.AssignedHost)
	requested := strings.TrimSpace(m.run.RequestedHost)
	if assigned == "" && requested == "" {
		return nil
	}
	if assigned != "" {
		disp := model.HostDisplayName(assigned, m.hosts)
		verdict := lookupHostVerdict(assigned, m.hosts)
		dotStyle := st.detailAccentVal
		if verdict != "" {
			dotStyle = verdictStyle(verdict, st)
		}
		shown := truncateText(disp, maxInt(6, valBudget-2))
		parts := []styledPart{
			{
				plain:    "● " + shown,
				rendered: dotStyle.Render("●") + " " + st.detailValue.Render(shown),
				width:    lipgloss.Width("● " + shown),
			},
		}
		if requested != "" && !strings.EqualFold(requested, "auto") {
			reqDisp := model.HostDisplayName(requested, m.hosts)
			if reqDisp != disp {
				parts = append(parts, makeStyledPart("requested:"+reqDisp, st.rowMuted))
			}
		}
		return parts
	}

	reqDisp := model.HostDisplayName(requested, m.hosts)
	return []styledPart{
		makeStyledPart(reqDisp, st.detailValue),
		makeStyledPart("requested", st.rowMuted),
	}
}

func (m *runDetailView) priorityParts(st styles) []styledPart {
	if m.run.Priority == "" {
		return nil
	}
	if m.run.Priority == model.PriorityNormal && m.run.Status != model.RunQueued {
		return nil
	}
	badge := m.run.Priority.Badge()
	bStyle := st.badgePriority
	switch m.run.Priority {
	case model.PriorityCritical:
		bStyle = st.badgeP0
	case model.PriorityHigh:
		bStyle = st.badgeP1
	case model.PriorityLow:
		bStyle = st.rowMuted
	}
	label := badge + " " + string(m.run.Priority)
	return []styledPart{
		{
			plain:    label,
			rendered: bStyle.Render(badge) + " " + st.detailValue.Render(string(m.run.Priority)),
			width:    lipgloss.Width(label),
		},
	}
}

func lookupHostVerdict(name string, hostList []model.HostMetrics) string {
	for _, h := range hostList {
		if h.Host == name || h.Alias == name || (h.RexHost != "" && h.RexHost == name) {
			return h.State()
		}
	}
	return ""
}

func formatRunTiming(st styles, run model.Run, now time.Time) []styledPart {
	switch {
	case run.StartedAt != nil && run.FinishedAt != nil:
		dur := formatRunDuration(run.FinishedAt.Sub(*run.StartedAt))
		return []styledPart{
			makeStyledPart(dur, st.detailValue),
			makeStyledPart("finished "+relativeAge(*run.FinishedAt, now), st.detailMutedVal),
		}
	case run.StartedAt != nil:
		if run.Status.IsActive() {
			return []styledPart{
				makeStyledPart("running "+formatRunDuration(now.Sub(*run.StartedAt)), st.detailAccentVal),
				makeStyledPart("started "+relativeAge(*run.StartedAt, now), st.detailMutedVal),
			}
		}
		return []styledPart{
			makeStyledPart("started "+relativeAge(*run.StartedAt, now), st.detailMutedVal),
		}
	case run.FinishedAt != nil:
		return []styledPart{
			makeStyledPart("finished "+relativeAge(*run.FinishedAt, now), st.detailMutedVal),
		}
	case !run.CreatedAt.IsZero():
		return []styledPart{
			makeStyledPart("created "+relativeAge(run.CreatedAt, now), st.detailMutedVal),
		}
	default:
		return nil
	}
}

func formatRunDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSec := int(d.Seconds())
	if totalSec < 60 {
		return fmt.Sprintf("%ds", totalSec)
	}
	if totalSec < 3600 {
		mins := totalSec / 60
		secs := totalSec % 60
		if secs == 0 {
			return fmt.Sprintf("%dm", mins)
		}
		return fmt.Sprintf("%dm %ds", mins, secs)
	}
	if totalSec < 86400 {
		hours := totalSec / 3600
		mins := (totalSec % 3600) / 60
		if mins == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh %dm", hours, mins)
	}
	days := totalSec / 86400
	hours := (totalSec % 86400) / 3600
	if hours == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd %dh", days, hours)
}

func formatIndentedLabel(label string) string {
	return strings.Repeat(" ", detailIndentWidth) + fmt.Sprintf("%-*s", detailLabelWidth-detailIndentWidth, label)
}

func detailValueBudget(width int) int {
	return maxInt(10, width-detailLabelWidth-1)
}

func appendIndentedField(body *[]string, labelStyle lipgloss.Style, valStyle lipgloss.Style, width int, label string, val string) {
	prefix := labelStyle.Render(formatIndentedLabel(label))
	indent := strings.Repeat(" ", detailLabelWidth+1)
	valBudget := detailValueBudget(width)
	for i, line := range wrapText(val, valBudget) {
		if i == 0 {
			*body = append(*body, prefix+" "+valStyle.Render(line))
		} else {
			*body = append(*body, indent+valStyle.Render(line))
		}
	}
}

func appendStyledPartsField(body *[]string, st styles, width int, label string, parts []styledPart) {
	if len(parts) == 0 {
		return
	}
	prefix := st.detailLabel.Render(formatIndentedLabel(label))
	indent := strings.Repeat(" ", detailLabelWidth+1)
	valBudget := detailValueBudget(width)
	sep := st.rowMuted.Render(" · ")
	const sepW = 3

	var lines []string
	cur := ""
	curW := 0
	flush := func() {
		if cur != "" {
			lines = append(lines, cur)
			cur = ""
			curW = 0
		}
	}

	for _, p := range parts {
		if p.width > valBudget && p.plain != "" {
			flush()
			for _, wl := range wrapText(p.plain, valBudget) {
				lines = append(lines, p.style.Render(wl))
			}
			continue
		}
		if cur == "" {
			cur = p.rendered
			curW = p.width
			continue
		}
		if curW+sepW+p.width <= valBudget {
			cur += sep + p.rendered
			curW += sepW + p.width
		} else {
			flush()
			cur = p.rendered
			curW = p.width
		}
	}
	flush()

	for i, line := range lines {
		if i == 0 {
			*body = append(*body, prefix+" "+line)
		} else {
			*body = append(*body, indent+line)
		}
	}
}

func (m *runDetailView) render(st styles, km keyMap, innerWidth int, height int, spinnerFrame string) []string {
	hasErr := m.hasErrorSection()
	headerLines := m.renderHeader(st, innerWidth, spinnerFrame, hasErr)

	body := make([]string, 0, 28)
	appendSection := func(section []string) {
		if len(section) == 0 {
			return
		}
		if len(body) > 0 {
			body = append(body, "")
		}
		body = append(body, section...)
	}

	appendSection(m.renderActionsSection(st, km, innerWidth))
	appendSection(m.renderDesignSection(st, innerWidth))
	appendSection(m.renderIssuesSection(st, innerWidth))
	appendSection(m.renderExecutionSection(st, innerWidth, time.Now()))
	appendSection(renderContextSection(st, m.run, innerWidth))
	appendSection(m.renderDeliverySection(st, innerWidth))
	appendSection(m.renderDebugSection(st, km, innerWidth))
	if hasErr {
		appendSection(m.renderErrorWithCopy(st, km, innerWidth))
	}

	m.overflow = len(body) > maxInt(1, height-len(headerLines))
	return layoutDetailPane(st, innerWidth, height, headerLines, body, &m.scroll)
}
