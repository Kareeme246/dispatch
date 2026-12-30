package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/trace"
	"github.com/Kareeme246/dispatch/internal/usage"
)

const (
	traceLoadingText = "Reading the run logs..."
	traceNoRunsText  = "No runs to trace yet. Dispatch an agent and see here how long it ran and on which machine."
)

func traceMark(phase trace.Phase) (glyph, about string) {
	switch phase {
	case trace.Working:
		return "▇", "working"
	case trace.Unlogged:
		return "░", "start to end, no activity log"
	case trace.Waiting:
		return "─", "waiting for you"
	case trace.Unseen:
		return "╌", "machine not answering"
	case trace.Queued:
		return "·", "queued"
	case trace.Starting:
		return "·", "starting"
	default:
		return " ", "no agent running"
	}
}

func (s styles) traceMarkStyle(phase trace.Phase, run model.Run) lipgloss.Style {
	if phase != trace.Working && phase != trace.Unlogged {
		return s.syncTag
	}
	if run.WasInterrupted() {
		return s.tinted(s.statusColorHex(model.RunFailed))
	}
	return s.tinted(s.statusColorHex(run.Status))
}

func (m *Model) renderTrace(lay layoutMetrics) string {
	s := m.traceScreen(lay)
	m.trace.scrollTo(s)

	lines := make([]string, 0, lay.paneInnerH)
	lines = append(lines, m.mainHintRow(s.width), m.renderTraceHeader(s.width), m.styles.dividerActive.Render(strings.Repeat("─", s.width)))
	lines = lines[len(lines)-lay.headRows:]
	switch {
	case !m.trace.loaded:
		lines = append(lines, m.styles.rowMuted.Render(truncateText(traceLoadingText, s.width)))
	case len(m.trace.traces) == 0:
		lines = append(lines, wrapEmptyStateLines(emptyStateEntriesFromText(traceNoRunsText, m.styles.rowMuted), s.width, lay.paneInnerH-len(lines))...)
	default:
		lines = append(lines, m.renderTraceSummary(s))
		lines = append(lines, m.renderTraceBody(s)...)
	}
	for len(lines) < lay.paneInnerH {
		lines = append(lines, "")
	}
	content := strings.Join(lines[:lay.paneInnerH], "\n")
	return lipgloss.NewStyle().Padding(0, paneGutter).Width(lay.width).MaxWidth(lay.width).Height(lay.paneOuterH).MaxHeight(lay.paneOuterH).Render(content)
}

func (m *Model) renderTraceHeader(width int) string {
	return fitWorkspaceHeader(m.styles, width, m.daemonStatusTag(width), true, m.version, m.updateAvailable(), func(leftBudget int) string {
		return m.appendCrumb(m.renderTabs(true, 0), leftBudget)
	})
}

func traceDates(from, to time.Time) string {
	last := to.Add(-time.Second)
	if dayStart(from).Equal(dayStart(last)) {
		return from.Format("Mon Jan 2")
	}
	return from.Format("Jan 2") + " - " + last.Format("Jan 2")
}

func counted(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func (m *Model) renderTraceSummary(s *traceScreen) string {
	st := m.styles
	v := m.trace
	left := []textSeg{{traceDates(s.from, s.to), st.previewTitle}}
	if proj, ok := m.selectedProject(); ok {
		left = append(left, textSeg{"  " + proj.Name, st.rowMuted})
	}
	facts := v.facts(s.shown())
	caps := []string{
		st.capFor(m.livePair(actTraceEarlier, actTraceLater), "earlier/later", st.rowMuted),
		st.capFor(m.livePair(actTraceCloser, actTraceWider), traceRanges[v.span].label, st.rowMuted),
		st.capFor(capText(m.liveKey(actTraceGroup)), v.group.label(), st.rowMuted),
	}
	dates := lipgloss.Width(left[0].text)
	right := joinCaps(caps...)
	for len(caps) > 0 && dates+2+lipgloss.Width(right) > s.width {
		caps = caps[1:]
		right = joinCaps(caps...)
	}
	room := maxInt(1, s.width-lipgloss.Width(right)-2)
	separator := "  "
	for _, fact := range facts {
		if segsWidth(left)+lipgloss.Width(separator+fact) > room {
			break
		}
		left = append(left, textSeg{separator + fact, st.rowMuted})
		separator = ", "
	}
	gap := strings.Repeat(" ", maxInt(0, s.width-minInt(segsWidth(left), room)-lipgloss.Width(right)))
	return renderSegs(left, room, nil) + gap + right
}

func (v *traceView) facts(shown []trace.Trace) []string {
	if len(shown) == 0 {
		return nil
	}
	parts := []string{counted(len(shown), "run")}
	if worked, unlogged := strings.CutPrefix(trace.Worked(shown...), "≤"); unlogged {
		parts = append(parts, "up to "+worked+" worked")
	} else if worked != "-" {
		parts = append(parts, worked+" worked")
	}
	for _, number := range []struct {
		text func(u usage.Usage) string
		unit string
	}{{tokensOf, " tokens"}, {costOf, ""}} {
		sum, complete := v.total(shown, number.text)
		switch {
		case sum == "":
		case complete:
			parts = append(parts, sum+number.unit)
		default:
			parts = append(parts, "at least "+sum+number.unit)
		}
	}
	return parts
}

func (m *Model) renderTraceBody(s *traceScreen) []string {
	if len(s.groups) == 0 {
		text := "No agent ran " + traceDates(s.from, s.to) + "."
		if key := m.livePair(actTraceEarlier, actTraceLater); key != "" {
			text += " Press " + key + " to go to the nearest runs before or after."
		}
		return append([]string{""}, wrapEmptyStateLines(emptyStateEntriesFromText(text, m.styles.rowMuted), s.width, s.listRows)...)
	}
	lines := m.renderTraceAxis(s)
	list := make([]string, 0, s.listRows)
	for i := m.trace.offset; i < len(s.lines) && len(list) < s.listRows; i++ {
		line := s.lines[i]
		if len(list) == 0 && line.run >= 0 && s.listRows > 1 {
			line.run = -1
		}
		list = append(list, m.renderTraceLine(s, line))
	}
	for len(list) < s.listRows {
		list = append(list, "")
	}
	lines = append(lines, list...)
	lines = append(lines, m.styles.dividerMuted.Render(strings.Repeat("─", s.width)))
	return append(lines, m.renderTraceDetails(s)...)
}

type traceRuler struct {
	cells []string
	used  []bool
}

func newTraceRuler(width int) traceRuler {
	r := traceRuler{cells: make([]string, width), used: make([]bool, width)}
	for i := range r.cells {
		r.cells[i] = " "
	}
	return r
}

func (r traceRuler) put(col int, text string) bool {
	width := lipgloss.Width(text)
	if col < 0 || col+width > len(r.cells) {
		return false
	}
	for i := maxInt(0, col-1); i < minInt(len(r.cells), col+width+1); i++ {
		if r.used[i] {
			return false
		}
	}
	for i, c := range []rune(text) {
		r.cells[col+i], r.used[col+i] = string(c), true
	}
	return true
}

func (r traceRuler) String() string { return strings.Join(r.cells, "") }

func (m *Model) renderTraceAxis(s *traceScreen) []string {
	st := m.styles
	days, clock := newTraceRuler(s.chart), newTraceRuler(s.chart)
	s.putDays(days)
	if s.to.Equal(m.trace.now) {
		clock.put(s.chart-len("now"), "now")
	}
	for _, stretch := range s.axis.Stretches {
		if stretch.Cut {
			text := "+" + shortDuration(stretch.To.Sub(stretch.From))
			clock.put(stretch.Col+(stretch.Cols-lipgloss.Width(text)+1)/2, text)
		}
	}
	s.putClock(clock)
	lead := strings.Repeat(" ", s.chartStart())
	titles := make([]string, 0, len(s.columns))
	for _, c := range s.columns {
		titles = append(titles, c.title)
	}
	last := st.syncTag.Render(s.numbers(titles))
	if s.axisRows == 1 {
		if dayStart(s.from).Equal(dayStart(s.to.Add(-time.Second))) {
			return []string{lead + st.syncTag.Render(clock.String()) + last}
		}
		return []string{lead + st.rowMuted.Render(days.String()) + last}
	}
	return []string{lead + st.rowMuted.Render(days.String()), lead + st.syncTag.Render(clock.String()) + last}
}

func (s *traceScreen) putDays(ruler traceRuler) {
	ticks := s.axis.DayTicks()
	fits := func(i int, format string) bool {
		end := s.chart
		if i+1 < len(ticks) {
			end = ticks[i+1].Col - 1
		}
		return ticks[i].Col+len(ticks[i].At.Format(format)) <= end
	}
	formats := []string{"Mon Jan 2", "Jan 2", "2"}
	for len(formats) > 1 {
		fitting := 0
		for i := range ticks {
			if fits(i, formats[0]) {
				fitting++
			}
		}
		if 3*fitting >= 2*len(ticks) {
			break
		}
		formats = formats[1:]
	}
	for i, tick := range ticks {
		for _, format := range formats {
			if fits(i, format) && ruler.put(tick.Col, tick.At.Format(format)) {
				break
			}
		}
	}
}

func (s *traceScreen) putClock(ruler traceRuler) {
	ticks := s.axis.ClockTicks(traceClockLabelGap)
	trial := traceRuler{cells: slices.Clone(ruler.cells), used: slices.Clone(ruler.used)}
	placed := 0
	for _, tick := range ticks {
		if trial.put(tick.Col, tick.At.Format("15:04")) {
			placed++
		}
	}
	if 3*placed >= len(ticks) {
		copy(ruler.cells, trial.cells)
	}
}

func (s *traceScreen) chartStart() int {
	if s.aside > 0 {
		return s.label + s.aside + 2
	}
	return s.label + 1
}

func (s *traceScreen) numbers(values []string) string {
	var b strings.Builder
	for i, c := range s.columns {
		b.WriteString("  " + strings.Repeat(" ", maxInt(0, c.width-lipgloss.Width(values[i]))) + truncateText(values[i], c.width))
	}
	return b.String()
}

func (m *Model) traceAside(run model.Run) string {
	if m.trace.group == traceByAgent {
		return model.HostDisplayName(run.AssignedHost, m.hosts)
	}
	return run.Harness
}

func (m *Model) traceLabel(run model.Run) string {
	if m.trace.group == traceByIssue {
		return joinHints(model.HostDisplayName(run.AssignedHost, m.hosts), run.Harness)
	}
	return strings.TrimSpace(formatRunIssueBadge(run) + " " + runTitle(run))
}

func (m *Model) renderTraceLine(s *traceScreen, line traceLine) string {
	st := m.styles
	if line.group < 0 {
		return strings.Repeat(" ", s.chartStart()) + s.renderMarks(st, 0)
	}
	group := s.groups[line.group]
	if line.run < 0 {
		return m.renderTraceGroup(s, group)
	}
	t := group.members[line.run]
	selected := t.Run.ID == m.trace.selected
	var highlight rowHighlight
	text := st.rowMuted
	if selected {
		highlight, text = st.highlighted, st.rowNormal
	}
	glyph, glyphStyle := runStatusGlyphParts(st, t.Run, m.spinner.View())
	segs := []textSeg{{padRight(truncateText(m.traceLabel(t.Run), s.label-2), s.label-2) + " ", text}}
	if s.aside > 0 {
		segs = append(segs, textSeg{padRight(truncateText(m.traceAside(t.Run), s.aside), s.aside) + " ", st.syncTag})
	}
	bar := renderSegs(m.traceBar(s, t, selected), s.chart, nil)
	var numbers []textSeg
	for i, c := range s.columns {
		style := st.rowMuted
		if i == 0 {
			style = st.rowNormal
		}
		value := c.run(t)
		numbers = append(numbers, textSeg{"  " + strings.Repeat(" ", maxInt(0, c.width-lipgloss.Width(value))) + truncateText(value, c.width), style})
	}
	return glyphStyle.Render(glyph) + " " + renderSegs(segs, s.chartStart()-2, highlight) + bar + renderSegs(numbers, s.width, highlight)
}

func (s *traceScreen) renderMarks(st styles, from int) string {
	var b strings.Builder
	for _, mark := range s.marks[from:] {
		if mark == "" {
			mark = " "
		}
		b.WriteString(mark)
	}
	return st.dividerMuted.Render(b.String())
}

func (m *Model) renderTraceGroup(s *traceScreen, group traceGroup) string {
	st := m.styles
	segs := []textSeg{{group.title, st.previewTitle}, {"  " + counted(len(group.members), "run"), st.syncTag}}
	if group.tag != "" {
		segs = append(segs, textSeg{"  " + group.tag, verdictStyle(group.tag, st)})
	}
	totals := make([]string, 0, len(s.columns))
	for _, c := range s.columns {
		total := ""
		if len(group.members) > 1 {
			total = c.total(group.members)
		}
		totals = append(totals, total)
	}
	numbers := s.numbers(totals)
	room := s.width - lipgloss.Width(numbers)
	used := minInt(room, segsWidth(segs)+1)
	line := renderSegs(segs, room-1, nil) + " "
	if used < s.chartStart() {
		line += strings.Repeat(" ", s.chartStart()-used)
		used = s.chartStart()
	}
	return line + s.renderMarks(st, used-s.chartStart()) + st.previewTitle.Render(numbers)
}

func (m *Model) traceBar(s *traceScreen, t trace.Trace, selected bool) []textSeg {
	st := m.styles
	empty := st.onRowSelected(st.dividerMuted)
	cells := s.axis.Cells(t)
	var segs []textSeg
	add := func(text string, style lipgloss.Style, joins bool) {
		if last := len(segs) - 1; joins && last >= 0 {
			segs[last].text += text
			return
		}
		segs = append(segs, textSeg{text, style})
	}
	var before trace.Phase
	for col, phase := range cells {
		glyph, _ := traceMark(phase)
		blank := glyph == " "
		style := st.traceMarkStyle(phase, t.Run)
		if selected {
			style = st.onRowSelected(style)
		}
		if blank {
			phase, style = "", st.dividerMuted
			if selected {
				style = empty
			}
			if s.marks[col] != "" {
				glyph = s.marks[col]
			}
		}
		switch {
		case !blank && col == 0 && t.Begin().Before(s.from):
			glyph = "‹"
		case !blank && col == len(cells)-1 && t.End().After(s.to):
			glyph = "›"
		}
		add(glyph, style, col > 0 && phase == before)
		before = phase
	}
	return segs
}

func (m *Model) renderTraceDetails(s *traceScreen) []string {
	st := m.styles
	t, ok := s.runAt(s.lineOf(m.trace.selected))
	if !ok {
		return nil
	}
	run := t.Run
	glyph, glyphStyle := runStatusGlyphParts(st, run, m.spinner.View())
	name := []textSeg{{glyph + " ", glyphStyle}, {strings.TrimSpace(formatRunIssueBadge(run) + "  " + runTitle(run)), st.previewTitle}}
	var right []textSeg
	if run.PRNumber > 0 {
		right = append(right, textSeg{formatPRBadge(run.PRNumber, run.PRState), st.prStateStyle(run.PRState)})
	}

	where := model.HostDisplayName(run.AssignedHost, m.hosts)
	if where == "" {
		where = "no machine yet"
	}
	project := ""
	if m.inOverview() {
		project = run.Project
	}
	facts := joinHints(where, strings.TrimSpace(run.Harness+" "+run.Model), run.Status.Label(), traceTimes(t, m.trace.now), project)

	phases := m.tracePhases(t, s.width)
	lines := []string{
		renderSplitLine(name, right, s.width, nil),
		st.rowMuted.Render(truncateText(facts, s.width)),
		renderSegs(phases, s.width, nil),
		renderSegs(m.traceUsage(run), s.width, nil),
	}
	switch s.detailRows {
	case 1:
		return []string{renderSegs(phases, s.width, nil)}
	case 2:
		return []string{lines[1], lines[2]}
	default:
		return lines[:s.detailRows]
	}
}

func (m *Model) tracePhases(t trace.Trace, width int) []textSeg {
	st := m.styles
	var phases []textSeg
	for _, phase := range trace.Phases {
		spent := t.Time(phase)
		if spent <= 0 {
			continue
		}
		mark, about := traceMark(phase)
		var part []textSeg
		if len(phases) > 0 {
			part = append(part, textSeg{"   ", st.rowMuted})
		}
		if mark != " " {
			part = append(part, textSeg{mark + " ", st.traceMarkStyle(phase, t.Run)})
		}
		part = append(part, textSeg{trace.TimeText(spent), st.rowNormal}, textSeg{" " + about, st.rowMuted})
		if len(phases) > 0 && segsWidth(phases)+segsWidth(part) > width {
			break
		}
		phases = append(phases, part...)
	}
	return phases
}

func traceTimes(t trace.Trace, now time.Time) string {
	begin := t.Begin()
	for _, s := range t.Spans {
		if s.Phase != trace.Queued && s.Phase != trace.Starting {
			begin = s.From
			break
		}
	}
	if begin.IsZero() {
		return ""
	}
	begin, end := begin.In(now.Location()), t.End().In(now.Location())
	text := begin.Format("Mon Jan 2 15:04") + " to "
	switch {
	case end.Equal(now):
		return text + "now"
	case dayStart(begin).Equal(dayStart(end)):
		return text + end.Format("15:04")
	default:
		return text + end.Format("Mon Jan 2 15:04")
	}
}

func (m *Model) traceUsage(run model.Run) []textSeg {
	st := m.styles
	u, ok := m.trace.usage[run.ID]
	if !ok {
		return nil
	}
	segs := []textSeg{{tokenText(u.Tokens()), st.rowNormal}, {" tokens", st.rowMuted}}
	if u.CacheRead > 0 {
		segs = append(segs, textSeg{"   " + tokenText(u.CacheRead), st.rowNormal}, textSeg{" read from cache", st.rowMuted})
	}
	if cost := costText(u.CostUSD); cost != "" {
		segs = append(segs, textSeg{"   " + cost, st.rowNormal}, textSeg{" at API prices, recorded by " + run.Harness, st.rowMuted})
	}
	return segs
}
