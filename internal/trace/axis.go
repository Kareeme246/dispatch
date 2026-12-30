package trace

import (
	"math"
	"slices"
	"sort"
	"time"
)

const (
	CutCols   = 3
	minCut    = 3 * time.Hour
	cutMargin = 10 * time.Minute
	cutEvery  = 8
)

type Stretch struct {
	From, To time.Time
	Col      int
	Cols     int
	Cut      bool
}

type Axis struct {
	From, To  time.Time
	Width     int
	Stretches []Stretch
}

type Tick struct {
	Col int
	At  time.Time
}

func NewAxis(from, to time.Time, traces []Trace, width int) Axis {
	a := Axis{From: from, To: to, Width: width}
	if width <= 0 || !to.After(from) {
		return a
	}
	cuts := chooseCuts(idleGaps(from, to, traces), to.Sub(from), width)
	shown := to.Sub(from)
	for _, c := range cuts {
		shown -= c.To.Sub(c.From)
	}
	scale := float64(width-CutCols*len(cuts)) / shown.Seconds()

	at, col, exact := from, 0, 0.0
	add := func(until time.Time, cut bool) {
		cols := CutCols
		if !cut {
			exact += until.Sub(at).Seconds() * scale
			cols = int(math.Round(exact)) - (col - CutCols*a.cutsSoFar())
		}
		if until.After(at) && cols > 0 {
			a.Stretches = append(a.Stretches, Stretch{From: at, To: until, Col: col, Cols: cols, Cut: cut})
			col += cols
		}
		at = until
	}
	for _, c := range cuts {
		add(c.From, false)
		add(c.To, true)
	}
	add(to, false)
	return a
}

func (a Axis) cutsSoFar() int {
	n := 0
	for _, s := range a.Stretches {
		if s.Cut {
			n++
		}
	}
	return n
}

func idleGaps(from, to time.Time, traces []Trace) []Span {
	var busy []Span
	for _, t := range traces {
		for _, s := range t.Spans {
			agentRan := s.Phase == Working || s.Phase == Unlogged || s.Phase == Starting
			if agentRan && s.From.Before(to) && s.To.After(from) {
				busy = append(busy, s)
			}
		}
	}
	if len(busy) == 0 {
		return nil
	}
	sort.Slice(busy, func(i, j int) bool { return busy[i].From.Before(busy[j].From) })
	var gaps []Span
	idle := from
	note := func(start, until time.Time) {
		if until.Sub(start) > minCut {
			gaps = append(gaps, Span{From: start.In(from.Location()), To: until.In(from.Location())})
		}
	}
	for _, s := range busy {
		start := idle
		if !idle.Equal(from) {
			start = idle.Add(cutMargin)
		}
		note(start, s.From.Add(-cutMargin))
		if s.To.After(idle) {
			idle = s.To
		}
	}
	if !idle.Equal(from) {
		note(idle.Add(cutMargin), to)
	}
	return gaps
}

func chooseCuts(gaps []Span, shown time.Duration, width int) []Span {
	sort.SliceStable(gaps, func(i, j int) bool { return gaps[i].To.Sub(gaps[i].From) > gaps[j].To.Sub(gaps[j].From) })
	cut := 0
	for cut < len(gaps) && cut < width/cutEvery {
		length := gaps[cut].To.Sub(gaps[cut].From)
		cols := length.Seconds() / shown.Seconds() * float64(width-CutCols*cut)
		if cols < CutCols+1 {
			break
		}
		shown -= length
		cut++
	}
	cuts := gaps[:cut]
	sort.Slice(cuts, func(i, j int) bool { return cuts[i].From.Before(cuts[j].From) })
	return cuts
}

func (a Axis) Col(t time.Time) int {
	for _, s := range a.Stretches {
		if t.Before(s.To) {
			return s.Col + s.colAt(t)
		}
	}
	return max(0, a.Width-1)
}

func (s Stretch) colAt(t time.Time) int {
	into := t.Sub(s.From).Seconds() / s.To.Sub(s.From).Seconds()
	return max(0, min(s.Cols-1, int(into*float64(s.Cols))))
}

func (s Stretch) timeAt(col int) time.Time {
	return s.From.Add(time.Duration(float64(s.To.Sub(s.From)) * float64(col) / float64(s.Cols)))
}

func (a Axis) timePerCol(t Trace, phase Phase) []time.Duration {
	spent := make([]time.Duration, a.Width)
	for _, span := range t.Spans {
		if span.Phase != phase {
			continue
		}
		for _, s := range a.Stretches {
			if !span.From.Before(s.To) || !span.To.After(s.From) {
				continue
			}
			for col := s.colAt(span.From); col <= s.colAt(span.To); col++ {
				overlap := earlier(span.To, s.timeAt(col+1)).Sub(later(span.From, s.timeAt(col)))
				spent[s.Col+col] += max(0, overlap)
			}
		}
	}
	return spent
}

func (a Axis) Cells(t Trace) []Phase {
	cells := make([]Phase, a.Width)
	if a.Width == 0 {
		return cells
	}
	covered, most := make([]time.Duration, a.Width), make([]time.Duration, a.Width)
	fullest, main := 0, Phase("")
	for _, phase := range Phases {
		spent := a.timePerCol(t, phase)
		for col, d := range spent {
			covered[col] += d
			if d > most[col] {
				most[col], cells[col] = d, phase
			}
			if main == "" && d > spent[fullest] {
				fullest = col
			}
		}
		if main == "" && spent[fullest] > 0 {
			main = phase
		}
	}
	for _, s := range a.Stretches {
		for i := range s.Cols {
			if 2*covered[s.Col+i] < s.timeAt(i+1).Sub(s.timeAt(i)) {
				cells[s.Col+i] = ""
			}
		}
	}
	a.markLoneWork(t, cells)
	if main != "" && !slices.Contains(cells, main) {
		cells[fullest] = main
	}
	return cells
}

func (a Axis) markLoneWork(t Trace, cells []Phase) {
	for _, s := range t.Spans {
		if s.Phase != Working && s.Phase != Unlogged || !s.From.Before(a.To) || !s.To.After(a.From) {
			continue
		}
		from, to := later(s.From, a.From), earlier(s.To, a.To)
		marked := slices.ContainsFunc(cells[a.Col(from):a.Col(to)+1], func(p Phase) bool { return p != "" && p != Stopped })
		if !marked {
			cells[a.Col(from.Add(to.Sub(from)/2))] = s.Phase
		}
	}
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

var clockSteps = []int{1, 5, 15, 30, 60, 120, 180, 360, 720}

func (a Axis) secondsPerCol() float64 {
	var seconds float64
	cols := 0
	for _, s := range a.Stretches {
		if !s.Cut {
			seconds += s.To.Sub(s.From).Seconds()
			cols += s.Cols
		}
	}
	return seconds / float64(max(1, cols))
}

func (a Axis) ClockTicks(apart int) []Tick {
	step := 0
	for _, minutes := range clockSteps {
		if float64(minutes*60) >= a.secondsPerCol()*float64(apart) {
			step = minutes
			break
		}
	}
	if step == 0 {
		return nil
	}
	var ticks []Tick
	for _, s := range a.Stretches {
		if s.Cut {
			continue
		}
		before := len(ticks)
		for day := startOfDay(s.From); day.Before(s.To); day = day.AddDate(0, 0, 1) {
			for minute := 0; minute < 24*60; minute += step {
				at := time.Date(day.Year(), day.Month(), day.Day(), 0, minute, 0, 0, day.Location())
				if !at.Before(s.From) && at.Before(s.To) {
					ticks = append(ticks, Tick{Col: a.Col(at), At: at})
				}
			}
		}
		if len(ticks) == before {
			ticks = append(ticks, Tick{Col: s.Col, At: s.From})
		}
	}
	return ticks
}

func (a Axis) DayTicks() []Tick {
	var ticks []Tick
	var last time.Time
	for _, s := range a.Stretches {
		if s.Cut {
			continue
		}
		for day := startOfDay(s.From); day.Before(s.To); day = day.AddDate(0, 0, 1) {
			if !day.Equal(last) {
				ticks = append(ticks, Tick{Col: a.Col(later(day, s.From)), At: day})
				last = day
			}
		}
	}
	return ticks
}
