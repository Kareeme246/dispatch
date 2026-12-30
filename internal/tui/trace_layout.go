package tui

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/trace"
	"github.com/Kareeme246/dispatch/internal/usage"
)

type traceGrouping int

const (
	traceByMachine traceGrouping = iota
	traceByIssue
	traceByAgent
	traceGroupings
)

func (g traceGrouping) label() string {
	return [traceGroupings]string{"by machine", "by issue", "by agent"}[g]
}

var traceRanges = []struct {
	days  int
	label string
}{{1, "1 day"}, {3, "3 days"}, {7, "7 days"}, {30, "30 days"}, {0, "all time"}}

const (
	defaultTraceRange  = 2
	traceNumbersWidth  = 108
	traceWorkedWidth   = 40
	traceAsideWidth    = 148
	traceRoomyRows     = 16
	traceDetailedRows  = 22
	traceClockLabelGap = 9
)

type traceGroup struct {
	key     string
	title   string
	tag     string
	members []trace.Trace
}

type traceLine struct {
	group int
	run   int
}

type traceScreen struct {
	from, to time.Time
	groups   []traceGroup
	lines    []traceLine

	width   int
	label   int
	aside   int
	chart   int
	columns []traceColumn
	axis    trace.Axis
	marks   []string

	axisRows   int
	listRows   int
	detailRows int
}

type traceColumn struct {
	title string
	width int
	run   func(t trace.Trace) string
	total func(members []trace.Trace) string
}

func dayStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func (v *traceView) window() (from, to time.Time) {
	now := v.now
	days := traceRanges[v.span].days
	if days == 0 {
		from = now.AddDate(0, 0, -1)
		for _, t := range v.traces {
			if begin := t.Begin(); !begin.IsZero() && begin.Before(from) {
				from = begin.In(now.Location())
			}
		}
		return from, now
	}
	last := dayStart(now)
	if !v.day.IsZero() {
		last = v.day
	}
	to = last.AddDate(0, 0, 1)
	if to.After(now) {
		to = now
	}
	return last.AddDate(0, 0, 1-days), to
}

func (v *traceView) endOn(day time.Time) {
	v.day = dayStart(day.In(v.now.Location()))
	if !v.day.Before(dayStart(v.now)) {
		v.day = time.Time{}
	}
}

func (v *traceView) reveal(runID string) {
	from, to := v.window()
	if t, ok := v.traces[runID]; ok && !t.Begin().IsZero() && !t.ShownIn(from, to) {
		v.endOn(t.End())
	}
}

func (v *traceView) shift(direction int) bool {
	days := traceRanges[v.span].days
	if days == 0 {
		return false
	}
	from, to := v.window()
	var nearest time.Time
	for _, t := range v.traces {
		for _, s := range t.Spans {
			switch {
			case s.Phase == trace.Stopped:
			case direction < 0 && s.From.Before(from):
				last := from.Add(-time.Second)
				if s.To.Before(last) {
					last = s.To
				}
				if nearest.IsZero() || last.After(nearest) {
					nearest = last
				}
			case direction > 0 && s.To.After(to):
				first := to
				if s.From.After(first) {
					first = s.From
				}
				if nearest.IsZero() || first.Before(nearest) {
					nearest = first
				}
			}
		}
	}
	if nearest.IsZero() {
		return false
	}
	nearest = dayStart(nearest.In(v.now.Location()))
	next := from.AddDate(0, 0, -1)
	if direction > 0 {
		next = dayStart(to.Add(-time.Second)).AddDate(0, 0, days)
		if first := nearest.AddDate(0, 0, days-1); first.After(next) {
			next = first
		}
	} else if nearest.Before(next.AddDate(0, 0, 1-days)) {
		next = nearest
	}
	v.endOn(next)
	return true
}

func (m *Model) traceGroupOf(run model.Run, by traceGrouping) traceGroup {
	switch by {
	case traceByIssue:
		all := run.AllIssues()
		if len(all) == 0 {
			return traceGroup{title: "no issue"}
		}
		title := formatIssueBadge(all[0].Source, all[0].ID)
		if text := strings.TrimSpace(all[0].Title); text != "" {
			title += " " + text
		}
		return traceGroup{key: run.Project + "/" + all[0].Key(), title: title}
	case traceByAgent:
		return traceGroup{key: run.Harness, title: run.Harness}
	default:
		name := model.HostDisplayName(run.AssignedHost, m.hosts)
		if name == "" {
			return traceGroup{title: "no machine yet"}
		}
		group := traceGroup{key: name, title: name}
		for _, h := range m.hosts {
			if h.Alias == name && (h.State() == "offline" || h.State() == "unreachable") {
				group.tag = h.State()
			}
		}
		return group
	}
}

func (m *Model) traceGroups(from, to time.Time) []traceGroup {
	v := m.trace
	at := map[string]int{}
	var groups []traceGroup
	for _, t := range v.traces {
		if !t.ShownIn(from, to) {
			continue
		}
		group := m.traceGroupOf(t.Run, v.group)
		i, ok := at[group.key]
		if !ok {
			i = len(groups)
			at[group.key] = i
			groups = append(groups, group)
		}
		groups[i].members = append(groups[i].members, t)
	}
	for _, g := range groups {
		sort.Slice(g.members, func(i, j int) bool {
			a, b := g.members[i], g.members[j]
			if !a.Begin().Equal(b.Begin()) {
				return a.Begin().Before(b.Begin())
			}
			return a.Run.ID < b.Run.ID
		})
	}
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if ra, rb := m.traceGroupRank(a), m.traceGroupRank(b); ra != rb {
			return ra < rb
		}
		if v.group == traceByIssue && !a.members[0].Begin().Equal(b.members[0].Begin()) {
			return a.members[0].Begin().Before(b.members[0].Begin())
		}
		return a.key < b.key
	})
	return groups
}

func (m *Model) traceGroupRank(g traceGroup) int {
	if g.key == "" {
		return len(m.hosts) + 1
	}
	if m.trace.group != traceByMachine {
		return 0
	}
	if i := slices.IndexFunc(m.hosts, func(h model.HostMetrics) bool { return h.Alias == g.key }); i >= 0 {
		return i
	}
	return len(m.hosts)
}

func (m *Model) traceScreen(lay layoutMetrics) *traceScreen {
	v := m.trace
	s := &traceScreen{width: maxInt(1, lay.width-2*paneGutter), axisRows: 1, detailRows: 1}
	s.from, s.to = v.window()
	s.groups = m.traceGroups(s.from, s.to)

	if lay.paneInnerH >= traceRoomyRows {
		s.axisRows, s.detailRows = 2, 2
	}
	if lay.paneInnerH >= traceDetailedRows {
		s.detailRows = 4
	}
	s.listRows = maxInt(1, lay.paneInnerH-lay.headRows-1-s.axisRows-1-s.detailRows)
	s.planLines()

	s.columns = v.columns(s)
	s.label = maxInt(16, minInt(44, s.width*26/100))
	if s.width >= traceAsideWidth && v.group != traceByIssue {
		for _, g := range s.groups {
			for _, t := range g.members {
				s.aside = maxInt(s.aside, minInt(14, lipgloss.Width(m.traceAside(t.Run))))
			}
		}
	}
	s.chart = s.width - s.label - 1
	if s.aside > 0 {
		s.chart -= s.aside + 1
	}
	for _, c := range s.columns {
		s.chart -= c.width + 2
	}
	s.chart = maxInt(1, s.chart)

	s.axis = trace.NewAxis(s.from, s.to, s.shown(), s.chart)
	s.marks = make([]string, s.chart)
	for _, tick := range s.axis.DayTicks() {
		s.marks[tick.Col] = "│"
	}
	for _, stretch := range s.axis.Stretches {
		s.marks[stretch.Col] = ""
		if stretch.Cut {
			s.marks[stretch.Col+stretch.Cols/2] = "╱"
		}
	}
	return s
}

func (s *traceScreen) planLines() {
	runs := 0
	for _, g := range s.groups {
		runs += len(g.members)
	}
	fits := runs+2*len(s.groups)-1 <= s.listRows
	spaced := fits || s.listRows >= groupSpacingMinRow && runs > 2*len(s.groups)
	for g := range s.groups {
		if g > 0 && spaced {
			s.lines = append(s.lines, traceLine{group: -1, run: -1})
		}
		s.lines = append(s.lines, traceLine{group: g, run: -1})
		for r := range s.groups[g].members {
			s.lines = append(s.lines, traceLine{group: g, run: r})
		}
	}
}

func (s *traceScreen) runAt(line int) (trace.Trace, bool) {
	if line < 0 || line >= len(s.lines) || s.lines[line].run < 0 {
		return trace.Trace{}, false
	}
	return s.groups[s.lines[line].group].members[s.lines[line].run], true
}

func (s *traceScreen) lineOf(runID string) int {
	for i := range s.lines {
		if t, ok := s.runAt(i); ok && t.Run.ID == runID {
			return i
		}
	}
	return -1
}

func (s *traceScreen) nextRun(line, direction int) (string, bool) {
	for i := line + direction; i >= 0 && i < len(s.lines); i += direction {
		if t, ok := s.runAt(i); ok {
			return t.Run.ID, true
		}
	}
	return "", false
}

func (v *traceView) scrollTo(s *traceScreen) {
	line := s.lineOf(v.selected)
	v.offset = maxInt(0, minInt(v.offset, len(s.lines)-s.listRows))
	if line < 0 {
		return
	}
	above := line
	if s.listRows > 1 {
		above--
	}
	v.offset = maxInt(minInt(v.offset, above), line-s.listRows+1)
	for v.offset > 0 && v.offset < above && s.startsBadly(v.offset) {
		v.offset++
	}
}

func (s *traceScreen) startsBadly(line int) bool {
	top := s.lines[line]
	return top.group < 0 || top.run == len(s.groups[top.group].members)-1
}

func (v *traceView) columns(s *traceScreen) []traceColumn {
	if s.width < traceWorkedWidth {
		return nil
	}
	columns := []traceColumn{{title: "worked", width: 8, run: func(t trace.Trace) string { return trace.Worked(t) }, total: func(members []trace.Trace) string { return trace.Worked(members...) }}}
	if s.width < traceNumbersWidth {
		return columns
	}
	number := func(title string, width int, text func(u usage.Usage) string) {
		total := func(members []trace.Trace) string {
			sum, complete := v.total(members, text)
			if sum == "" || complete {
				return sum
			}
			return "≥" + sum
		}
		if total(s.shown()) == "" {
			return
		}
		columns = append(columns, traceColumn{
			title: title, width: width, total: total,
			run: func(t trace.Trace) string { return text(v.usage[t.Run.ID]) },
		})
	}
	number("tokens", 6, tokensOf)
	number("cost", 8, costOf)
	return columns
}

func (v *traceView) total(members []trace.Trace, text func(u usage.Usage) string) (sum string, complete bool) {
	var all usage.Usage
	complete = true
	for _, t := range members {
		u := v.usage[t.Run.ID]
		all = all.Plus(u)
		complete = complete && (!t.Started() || text(u) != "")
	}
	return text(all), complete
}

func (s *traceScreen) shown() []trace.Trace {
	var all []trace.Trace
	for _, g := range s.groups {
		all = append(all, g.members...)
	}
	return all
}

func tokensOf(u usage.Usage) string { return tokenText(u.Tokens()) }

func costOf(u usage.Usage) string { return costText(u.CostUSD) }

func tokenText(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 999_500:
		return fmt.Sprintf("%.0fK", float64(n)/1000)
	case n < 99_950_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	default:
		return fmt.Sprintf("%.0fM", float64(n)/1e6)
	}
}

func costText(usd float64) string {
	switch {
	case usd <= 0:
		return ""
	case usd < 0.01:
		return "<$0.01"
	case usd < 1000:
		return fmt.Sprintf("$%.2f", usd)
	default:
		return fmt.Sprintf("$%.0f", usd)
	}
}
