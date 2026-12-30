package trace

import (
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

var day = time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)

func at(hour, minute int) time.Time {
	return day.Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute)
}

func ptr(t time.Time) *time.Time { return &t }

func event(when time.Time, status model.RunStatus) model.RunEvent {
	return model.RunEvent{Timestamp: when, Status: status}
}

func expectSpans(t *testing.T, got Trace, want ...Span) {
	t.Helper()
	if len(got.Spans) != len(want) {
		t.Fatalf("spans = %v, want %v", got.Spans, want)
	}
	for i, w := range want {
		if g := got.Spans[i]; g.Phase != w.Phase || !g.From.Equal(w.From) || !g.To.Equal(w.To) {
			t.Fatalf("span %d = %v, want %v", i, g, w)
		}
	}
}

func TestSpansFollowTheRecordedStatusChanges(t *testing.T) {
	run := model.Run{Status: model.RunFinished, CreatedAt: at(9, 0), StartedAt: ptr(at(9, 31)), FinishedAt: ptr(at(18, 0)), UpdatedAt: at(20, 0)}
	got := New(run, []model.RunEvent{
		event(at(9, 0), model.RunQueued),
		event(at(9, 30), model.RunProvisioning),
		event(at(9, 31), model.RunWorking),
		event(at(10, 0), model.RunWorking),
		event(at(10, 30), model.RunBlocked),
		event(at(11, 0), model.RunWorking),
		event(at(12, 0), model.RunDisconnected),
		event(at(12, 5), model.RunWorking),
		event(at(13, 0), model.RunIdle),
		event(at(15, 0), model.RunParked),
		event(at(17, 0), model.RunWorking),
		{Timestamp: at(17, 30), Status: ""},
		event(at(18, 0), model.RunFinished),
		event(at(19, 0), model.RunFinished),
	}, at(23, 0))
	expectSpans(t, got,
		Span{Queued, at(9, 0), at(9, 30)},
		Span{Starting, at(9, 30), at(9, 31)},
		Span{Working, at(9, 31), at(10, 30)},
		Span{Waiting, at(10, 30), at(11, 0)},
		Span{Working, at(11, 0), at(12, 0)},
		Span{Unseen, at(12, 0), at(12, 5)},
		Span{Working, at(12, 5), at(13, 0)},
		Span{Waiting, at(13, 0), at(15, 0)},
		Span{Stopped, at(15, 0), at(17, 0)},
		Span{Working, at(17, 0), at(18, 0)},
	)
	if worked := got.Time(Working); worked != 3*time.Hour+54*time.Minute {
		t.Fatalf("worked %v", worked)
	}
}

func TestSpansWithMissingTimes(t *testing.T) {
	now := at(12, 0)
	cases := []struct {
		name   string
		run    model.Run
		events []model.RunEvent
		want   []Span
	}{
		{"still working", model.Run{Status: model.RunWorking, CreatedAt: at(9, 0)},
			[]model.RunEvent{event(at(9, 5), model.RunWorking)},
			[]Span{{Queued, at(9, 0), at(9, 5)}, {Working, at(9, 5), now}}},
		{"never started", model.Run{Status: model.RunQueued, CreatedAt: at(9, 0)}, nil,
			[]Span{{Queued, at(9, 0), now}}},
		{"cancelled before it started", model.Run{Status: model.RunCancelled, CreatedAt: at(9, 0), FinishedAt: ptr(at(10, 0))}, nil,
			[]Span{{Queued, at(9, 0), at(10, 0)}}},
		{"no activity log", model.Run{Status: model.RunFinished, CreatedAt: at(9, 0), StartedAt: ptr(at(9, 10)), FinishedAt: ptr(at(11, 0))}, nil,
			[]Span{{Queued, at(9, 0), at(9, 10)}, {Unlogged, at(9, 10), at(11, 0)}}},
		{"no finish time", model.Run{Status: model.RunFailed, CreatedAt: at(9, 0), UpdatedAt: at(10, 0)},
			[]model.RunEvent{event(at(9, 5), model.RunWorking)},
			[]Span{{Queued, at(9, 0), at(9, 5)}, {Working, at(9, 5), at(10, 0)}}},
		{"log ends before the current status", model.Run{Status: model.RunWorking, CreatedAt: at(9, 0), StartedAt: ptr(at(9, 30)), UpdatedAt: at(11, 0)},
			[]model.RunEvent{event(at(9, 0), model.RunQueued)},
			[]Span{{Queued, at(9, 0), at(9, 30)}, {Unlogged, at(9, 30), now}}},
		{"log ends before it asked for an answer", model.Run{Status: model.RunIdle, CreatedAt: at(9, 0), StartedAt: ptr(at(9, 30)), UpdatedAt: at(11, 0)}, nil,
			[]Span{{Queued, at(9, 0), at(9, 30)}, {Unlogged, at(9, 30), at(11, 0)}, {Waiting, at(11, 0), now}}},
		{"host stopped answering", model.Run{Status: model.RunDisconnected, CreatedAt: at(9, 0), DisconnectedAt: ptr(at(10, 0)), UpdatedAt: at(11, 0)},
			[]model.RunEvent{event(at(9, 0), model.RunWorking)},
			[]Span{{Working, at(9, 0), at(10, 0)}, {Unseen, at(10, 0), now}}},
		{"clock went backwards", model.Run{Status: model.RunFinished, CreatedAt: at(9, 0), FinishedAt: ptr(at(8, 0))},
			[]model.RunEvent{event(at(8, 30), model.RunWorking)}, nil},
		{"no times at all", model.Run{Status: model.RunFinished}, nil, nil},
		{"created in the future", model.Run{Status: model.RunQueued, CreatedAt: at(13, 0)}, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { expectSpans(t, New(tc.run, tc.events, now), tc.want...) })
	}
}

func worked(spans ...[2]time.Time) Trace {
	var t Trace
	for _, s := range spans {
		t.Spans = append(t.Spans, Span{Working, s[0], s[1]})
	}
	return t
}

func checkAxis(t *testing.T, a Axis) {
	t.Helper()
	col, when := 0, a.From
	for _, s := range a.Stretches {
		if s.Col != col || !s.From.Equal(when) || s.Cols <= 0 {
			t.Fatalf("stretch %+v does not follow on from column %d at %v", s, col, when)
		}
		col, when = col+s.Cols, s.To
	}
	if col != a.Width || !when.Equal(a.To) {
		t.Fatalf("axis ends at column %d %v, want %d %v", col, when, a.Width, a.To)
	}
}

func cutLengths(a Axis) []time.Duration {
	var out []time.Duration
	for _, s := range a.Stretches {
		if s.Cut {
			out = append(out, s.To.Sub(s.From))
		}
	}
	return out
}

func TestAxisCutsLongIdleTimeAndKeepsShortBreaks(t *testing.T) {
	night := worked([2]time.Time{at(9, 0), at(12, 0)}, [2]time.Time{at(12, 40), at(18, 0)})
	morning := worked([2]time.Time{at(33, 0), at(36, 0)})
	a := NewAxis(at(8, 50), at(36, 0), []Trace{night, morning}, 80)
	checkAxis(t, a)
	if cuts := cutLengths(a); len(cuts) != 1 || cuts[0] != 15*time.Hour-2*cutMargin {
		t.Fatalf("cuts = %v, want the night only", cuts)
	}
	if before, after := a.Col(at(18, 0)), a.Col(at(33, 0)); after-before > CutCols+4 {
		t.Fatalf("the night still takes %d columns", after-before)
	}
}

func TestAxisKeepsOneScaleOutsideCuts(t *testing.T) {
	a := NewAxis(at(0, 0), at(72, 0), []Trace{worked([2]time.Time{at(9, 0), at(17, 0)}, [2]time.Time{at(57, 0), at(61, 0)})}, 120)
	checkAxis(t, a)
	long, short := a.Col(at(17, 0))-a.Col(at(9, 0)), a.Col(at(61, 0))-a.Col(at(57, 0))
	if long < 2*short-2 || long > 2*short+2 {
		t.Fatalf("8h takes %d columns and 4h takes %d", long, short)
	}
}

func TestAxisWithoutWorkHasNoCuts(t *testing.T) {
	queued := Trace{Spans: []Span{{Queued, at(1, 0), at(20, 0)}}}
	a := NewAxis(at(0, 0), at(24, 0), []Trace{queued}, 60)
	checkAxis(t, a)
	if len(a.Stretches) != 1 {
		t.Fatalf("stretches = %+v", a.Stretches)
	}
}

func TestAxisSurvivesEveryWidth(t *testing.T) {
	var runs []Trace
	for d := range 30 {
		runs = append(runs, worked([2]time.Time{at(24*d+9, 0), at(24*d+9, 1)}, [2]time.Time{at(24*d+15, 0), at(24*d+19, 0)}))
	}
	for width := 1; width < 220; width++ {
		a := NewAxis(at(0, 0), at(24*30, 0), runs, width)
		checkAxis(t, a)
		for _, r := range runs {
			if cells := a.Cells(r); len(cells) != width {
				t.Fatalf("width %d gave %d cells", width, len(cells))
			}
		}
	}
}

func countCells(cells []Phase, p Phase) int {
	n := 0
	for _, c := range cells {
		if c == p {
			n++
		}
	}
	return n
}

func TestCellsShowAShortRunNextToALongOne(t *testing.T) {
	short := Trace{Spans: []Span{{Queued, at(5, 0), at(5, 1)}, {Working, at(5, 1), at(5, 1).Add(20 * time.Second)}, {Waiting, at(5, 1).Add(20 * time.Second), at(5, 9)}}}
	a := NewAxis(at(0, 0), at(20, 0), []Trace{worked([2]time.Time{at(0, 0), at(20, 0)}), short}, 40)
	if got := countCells(a.Cells(short), Working); got != 1 {
		t.Fatalf("a 20 second run has %d working cells, want 1", got)
	}
}

func TestCellsRoundToTheNearestColumn(t *testing.T) {
	across := worked([2]time.Time{at(5, 50), at(6, 10)})
	uneven := worked([2]time.Time{at(2, 40), at(5, 40)})
	a := NewAxis(at(0, 0), at(20, 0), []Trace{worked([2]time.Time{at(0, 0), at(20, 0)})}, 20)
	if got := countCells(a.Cells(across), Working); got != 1 {
		t.Fatalf("20 minutes across two hours take %d columns, want 1", got)
	}
	if got := countCells(a.Cells(uneven), Working); got != 3 {
		t.Fatalf("3 hours take %d columns, want 3", got)
	}
	queued := Trace{Spans: []Span{{Queued, at(4, 0), at(4, 5)}}}
	if got := countCells(a.Cells(queued), Queued); got != 1 {
		t.Fatalf("a run that never started has %d columns, want 1", got)
	}
}

func TestCellsKeepAShortReturnToWorkAfterAPause(t *testing.T) {
	run := Trace{Spans: []Span{{Working, at(1, 0), at(9, 0)}, {Stopped, at(9, 0), at(30, 0)}, {Working, at(30, 0), at(30, 20)}, {Waiting, at(30, 20), at(36, 0)}, {Working, at(36, 0), at(36, 5)}}}
	a := NewAxis(at(0, 0), at(40, 0), []Trace{worked([2]time.Time{at(0, 0), at(40, 0)}), run}, 20)
	cells := a.Cells(run)
	if cells[15] != Waiting || countCells(cells, Working) != 6 || cells[18] != Working {
		t.Fatalf("cells = %q", cells)
	}
	paused := Trace{Spans: []Span{{Working, at(1, 0), at(9, 0)}, {Stopped, at(9, 0), at(30, 0)}, {Working, at(30, 0), at(30, 20)}}}
	if cells := a.Cells(paused); cells[15] != Working {
		t.Fatalf("20 minutes of work a day later are gone: %q", cells)
	}
}

func TestCellsKeepOverlappingRunsAligned(t *testing.T) {
	first, second := worked([2]time.Time{at(1, 0), at(6, 0)}), worked([2]time.Time{at(4, 0), at(9, 0)})
	a := NewAxis(at(0, 0), at(10, 0), []Trace{first, second}, 100)
	one, two := a.Cells(first), a.Cells(second)
	for col := range 100 {
		inBoth := one[col] == Working && two[col] == Working
		if want := col >= 40 && col < 60; inBoth != want {
			t.Fatalf("column %d overlap = %v, want %v", col, inBoth, want)
		}
	}
}

func TestTicksUseRoundTimes(t *testing.T) {
	a := NewAxis(at(8, 20), at(20, 20), []Trace{worked([2]time.Time{at(8, 20), at(20, 20)})}, 72)
	ticks := a.ClockTicks(9)
	if len(ticks) != 6 {
		t.Fatalf("got %d ticks, want one every two hours: %v", len(ticks), ticks)
	}
	for _, tick := range ticks {
		if tick.At.Minute() != 0 || tick.At.Hour()%2 != 0 {
			t.Fatalf("tick at %v is not a round time", tick.At)
		}
	}
	if days := NewAxis(at(0, 0), at(24*20, 0), nil, 72); len(days.ClockTicks(9)) != 0 || len(days.DayTicks()) != 20 {
		t.Fatalf("a 20 day axis should be labelled by day only")
	}
}

func TestTicksFollowTheViewersClock(t *testing.T) {
	zone := time.FixedZone("half past", 5*3600+1800)
	from, to := at(0, 0).In(zone), at(48, 0).In(zone)
	a := NewAxis(from, to, []Trace{worked([2]time.Time{at(3, 0), at(8, 0)}, [2]time.Time{at(30, 0), at(34, 0)})}, 90)
	if len(cutLengths(a)) == 0 {
		t.Fatal("expected a cut")
	}
	for _, tick := range a.ClockTicks(9) {
		if _, offset := tick.At.Zone(); offset != 5*3600+1800 || tick.At.Minute() != 0 {
			t.Fatalf("tick %v is not on the viewer's clock", tick.At)
		}
	}
}

func TestEveryStretchIsLabelled(t *testing.T) {
	a := NewAxis(at(0, 0), at(48, 0), []Trace{worked([2]time.Time{at(9, 20), at(9, 40)}, [2]time.Time{at(33, 20), at(33, 40)}, [2]time.Time{at(14, 0), at(19, 0)})}, 60)
	for _, s := range a.Stretches {
		labelled := s.Cut
		for _, tick := range a.ClockTicks(9) {
			labelled = labelled || tick.Col >= s.Col && tick.Col < s.Col+s.Cols
		}
		if !labelled {
			t.Fatalf("stretch %+v has no time label", s)
		}
	}
}

func TestShownInIgnoresTimeWithoutAnAgent(t *testing.T) {
	parked := Trace{Spans: []Span{{Working, at(1, 0), at(2, 0)}, {Stopped, at(2, 0), at(90, 0)}}}
	if !parked.ShownIn(at(0, 0), at(24, 0)) || parked.ShownIn(at(24, 0), at(48, 0)) {
		t.Fatal("a parked run belongs to the day it worked on")
	}
	if !parked.End().Equal(at(2, 0)) {
		t.Fatalf("end = %v", parked.End())
	}
}
