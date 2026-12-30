package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/trace"
	"github.com/Kareeme246/dispatch/internal/usage"
)

const (
	ctxTrace keyContext = "trace"

	actTrace        keyAction = "trace"
	actTraceEarlier keyAction = "trace_earlier"
	actTraceLater   keyAction = "trace_later"
	actTraceCloser  keyAction = "trace_shorter"
	actTraceWider   keyAction = "trace_longer"
	actTraceGroup   keyAction = "trace_group"

	cmdTrace      commandID = "trace"
	cmdTraceList  commandID = "trace_list"
	cmdTraceMove  commandID = "trace_move"
	cmdTraceRange commandID = "trace_range"
	cmdTraceGroup commandID = "trace_group"
	cmdTraceOpen  commandID = "trace_open"

	traceRefresh = 10 * time.Second
)

var inTrace = commandPlace{ctxTrace, sectionTrace}

func traceCommands() []command {
	return []command{
		{id: cmdTrace, label: "Trace: when and where runs worked", short: "trace", action: actTrace, places: places(inHistory), cli: literalCLI("dispatch run trace"), run: appAction(actTrace)},
		{id: cmdTraceList, label: "Back to the list of runs", short: "list", action: actTrace, places: places(inTrace)},
		{id: cmdTraceOpen, label: "Show the details of the run", short: "details", action: actOpen, pair: actInfo, places: places(inTrace)},
		{id: cmdTraceMove, label: "Go to earlier / later runs", short: "move", action: actTraceEarlier, pair: actTraceLater, places: places(inTrace)},
		{id: cmdTraceRange, label: "Show a shorter / longer time", short: "range", action: actTraceCloser, pair: actTraceWider, places: places(inTrace)},
		{id: cmdTraceGroup, label: "Group by machine, issue or agent", short: "group", action: actTraceGroup, places: places(inTrace)},
	}
}

type traceView struct {
	group    traceGrouping
	span     int
	day      time.Time
	selected string
	offset   int

	loaded bool
	now    time.Time
	events map[string][]model.RunEvent
	usage  map[string]usage.Usage
	readAt map[string]time.Time
	reader *usage.Reader
	traces map[string]trace.Trace
}

type traceReadMsg struct {
	view   *traceView
	runs   []model.Run
	events map[string][]model.RunEvent
	usage  map[string]usage.Usage
}

type traceTickMsg struct {
	view *traceView
}

func (m *Model) traceOpen() bool {
	return m.trace != nil && m.isHistoryTab() && m.activePane == paneMain && !m.hasFocusView() && m.wizard == nil
}

func (m *Model) openTrace() tea.Cmd {
	if m.activePane != paneMain || !m.isHistoryTab() {
		m.setToast("Open the History tab to see the trace of past runs", true)
		return nil
	}
	m.trace = &traceView{
		span:   defaultTraceRange,
		now:    time.Now(),
		events: map[string][]model.RunEvent{},
		usage:  map[string]usage.Usage{},
		readAt: map[string]time.Time{},
		reader: usage.NewReader(m.harnessReg, m.runner),
	}
	if run, ok := m.selectedRun(); ok {
		m.trace.selected = run.ID
	}
	return m.readTraceCmd()
}

func (m *Model) closeTrace() {
	selected := m.trace.selected
	m.trace = nil
	m.reselectRun(selected)
}

func (m *Model) readTraceCmd() tea.Cmd {
	v, store := m.trace, m.store
	var runs []model.Run
	for _, run := range m.runs {
		read, ok := v.readAt[run.ID]
		if m.runInScope(run) && (!ok || run.Status.IsLive() || !read.Equal(run.UpdatedAt)) {
			runs = append(runs, run)
		}
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), traceRefresh)
		defer cancel()
		msg := traceReadMsg{view: v, runs: runs, events: map[string][]model.RunEvent{}, usage: map[string]usage.Usage{}}
		for _, run := range runs {
			if store != nil && run.RunDir != "" {
				msg.events[run.ID], _ = store.ReadEvents(run.RunDir)
			}
			if used, ok := v.reader.Read(ctx, run); ok {
				msg.usage[run.ID] = used
			}
		}
		return msg
	}
}

func (m *Model) handleTraceRead(msg traceReadMsg) tea.Cmd {
	v := m.trace
	if v == nil || v != msg.view {
		return nil
	}
	for _, run := range msg.runs {
		v.readAt[run.ID] = run.UpdatedAt
		v.events[run.ID] = msg.events[run.ID]
		if used, ok := msg.usage[run.ID]; ok {
			v.usage[run.ID] = used
		} else {
			delete(v.usage, run.ID)
		}
	}
	m.rebuildTrace()
	if !v.loaded {
		v.loaded = true
		v.reveal(v.selected)
		if from, to := v.window(); len(m.traceGroups(from, to)) == 0 {
			v.shift(-1)
		}
	}
	m.keepTraceSelection(-1)
	return tea.Tick(traceRefresh, func(time.Time) tea.Msg { return traceTickMsg{view: v} })
}

func (m *Model) handleTraceTick(msg traceTickMsg) tea.Cmd {
	if m.trace == nil || m.trace != msg.view {
		return nil
	}
	return m.readTraceCmd()
}

func (m *Model) rebuildTrace() {
	v := m.trace
	v.now = time.Now()
	v.traces = make(map[string]trace.Trace, len(m.runs))
	for _, run := range m.runs {
		if m.runInScope(run) {
			v.traces[run.ID] = trace.New(run, v.events[run.ID], v.now)
		}
	}
}

func (m *Model) keepTraceSelection(direction int) {
	v := m.trace
	s := m.traceScreen(m.computeLayout())
	if s.lineOf(v.selected) < 0 {
		from := -1
		if direction < 0 {
			from = len(s.lines)
		}
		v.selected, _ = s.nextRun(from, direction)
	}
	v.scrollTo(s)
}

func (m *Model) handleTraceAction(action keyAction) tea.Cmd {
	v := m.trace
	switch action {
	case actTrace:
		m.closeTrace()
	case actMoveDown, actMoveUp, actTop, actBottom:
		m.moveTraceCursor(action)
	case actOpen, actInfo:
		if run, ok := m.findRunByID(v.selected); ok {
			m.openRunDetail(run, "")
		}
	case actTraceEarlier, actTraceLater:
		direction, none := -1, "No earlier runs"
		if action == actTraceLater {
			direction, none = 1, "No later runs"
		}
		if traceRanges[v.span].days == 0 {
			none = "All runs are shown already"
		}
		if !v.shift(direction) {
			m.setToast(none, false)
			return nil
		}
		m.keepTraceSelection(direction)
	case actTraceCloser, actTraceWider:
		span := v.span + 1
		if action == actTraceCloser {
			span = v.span - 1
		}
		if span >= 0 && span < len(traceRanges) {
			v.span = span
			v.reveal(v.selected)
			m.keepTraceSelection(-1)
		}
	case actTraceGroup:
		v.group = (v.group + 1) % traceGroupings
		m.keepTraceSelection(-1)
	}
	return nil
}

func (m *Model) moveTraceCursor(action keyAction) {
	v := m.trace
	s := m.traceScreen(m.computeLayout())
	from, direction := s.lineOf(v.selected), 1
	switch action {
	case actMoveUp:
		direction = -1
	case actTop:
		from = -1
	case actBottom:
		from, direction = len(s.lines), -1
	}
	if next, ok := s.nextRun(from, direction); ok {
		v.selected = next
	}
	v.scrollTo(s)
}

func (m *Model) traceHints() []string {
	if _, ok := m.findRunByID(m.trace.selected); !ok {
		return nil
	}
	return []string{keyHint(keyText(m.liveKey(actOpen)), "details"), keyHint(m.livePair(actMoveDown, actMoveUp), "select")}
}
