package trace

import (
	"sort"
	"time"

	"github.com/Kareeme246/dispatch/internal/model"
)

type Phase string

const (
	Queued   Phase = "queued"
	Starting Phase = "starting"
	Working  Phase = "working"
	Waiting  Phase = "waiting"
	Unseen   Phase = "disconnected"
	Stopped  Phase = "stopped"
	Unlogged Phase = "unlogged"
)

var Phases = []Phase{Working, Unlogged, Waiting, Unseen, Queued, Starting, Stopped}

type Span struct {
	Phase Phase     `json:"phase"`
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
}

type Trace struct {
	Run   model.Run
	Spans []Span
}

func phaseOf(status model.RunStatus) Phase {
	switch status {
	case model.RunQueued:
		return Queued
	case model.RunProvisioning:
		return Starting
	case model.RunWorking:
		return Working
	case model.RunBlocked, model.RunIdle:
		return Waiting
	case model.RunDisconnected:
		return Unseen
	case model.RunParked, model.RunAwaitingMerge:
		return Stopped
	default:
		return ""
	}
}

type recorder struct {
	spans []Span
	phase Phase
	since time.Time
}

func (r *recorder) enter(phase Phase, at time.Time) {
	if at.Before(r.since) {
		at = r.since
	}
	if phase == r.phase {
		return
	}
	if r.phase != "" && at.After(r.since) {
		r.spans = append(r.spans, Span{Phase: r.phase, From: r.since, To: at})
	}
	r.phase, r.since = phase, at
}

func (r *recorder) beforeStart() bool {
	return r.phase == Queued || r.phase == Starting
}

func New(run model.Run, events []model.RunEvent, now time.Time) Trace {
	changes := make([]model.RunEvent, 0, len(events))
	for _, e := range events {
		if !e.Timestamp.IsZero() && model.ValidRunStatus(e.Status) {
			changes = append(changes, e)
		}
	}
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].Timestamp.Before(changes[j].Timestamp) })

	begin := run.CreatedAt
	if begin.IsZero() && len(changes) > 0 {
		begin = changes[0].Timestamp
	}
	if begin.IsZero() && run.StartedAt != nil {
		begin = *run.StartedAt
	}
	if begin.IsZero() || begin.After(now) {
		return Trace{Run: run}
	}

	rec := recorder{phase: Queued, since: begin}
	for _, e := range changes {
		rec.enter(phaseOf(e.Status), e.Timestamp)
	}
	current := phaseOf(run.Status)
	if rec.beforeStart() && run.StartedAt != nil {
		rec.enter(Unlogged, *run.StartedAt)
	}
	if current != "" && (current != Working || rec.phase != Unlogged) {
		rec.enter(current, run.WaitingSince())
	}
	end := now
	if current == "" {
		end = run.UpdatedAt
		if run.FinishedAt != nil {
			end = *run.FinishedAt
		}
	}
	rec.enter("", end)
	return Trace{Run: run, Spans: rec.spans}
}

func (t Trace) Time(phases ...Phase) time.Duration {
	var sum time.Duration
	for _, s := range t.Spans {
		for _, p := range phases {
			if s.Phase == p {
				sum += s.To.Sub(s.From)
			}
		}
	}
	return sum
}

func (t Trace) Started() bool {
	return t.Time(Working, Waiting, Unseen, Unlogged) > 0
}

func (t Trace) Begin() time.Time {
	if len(t.Spans) == 0 {
		return time.Time{}
	}
	return t.Spans[0].From
}

func (t Trace) End() time.Time {
	end := t.Begin()
	for _, s := range t.Spans {
		if s.Phase != Stopped {
			end = s.To
		}
	}
	return end
}

func (t Trace) ShownIn(from, to time.Time) bool {
	for _, s := range t.Spans {
		if s.Phase != Stopped && s.From.Before(to) && s.To.After(from) {
			return true
		}
	}
	return false
}
