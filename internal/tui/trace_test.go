package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/store"
	"github.com/Kareeme246/dispatch/internal/trace"
	"github.com/Kareeme246/dispatch/internal/usage"
)

type tracedRun struct {
	id, host, harness, issue, title string
	begin                           time.Time
	steps                           []tracedStep
	status                          model.RunStatus
	usage                           usage.Usage
}

type tracedStep struct {
	status  model.RunStatus
	minutes int
}

func addTracedRun(t *testing.T, st *store.Store, r tracedRun) {
	t.Helper()
	run := model.Run{
		ID: r.id, Project: "alpha", Source: "github", IssueID: r.issue, IssueTitle: r.title, Harness: r.harness,
		AssignedHost: r.host, Status: r.status, CreatedAt: r.begin.UTC(), RunDir: filepath.Join(t.TempDir(), r.id),
		Sandbox: model.RunSandbox{Provider: model.SandboxNone},
	}
	at := run.CreatedAt
	record := func(status model.RunStatus) {
		if err := st.AppendEvent(run.RunDir, model.RunEvent{Timestamp: at, RunID: r.id, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range r.steps {
		if s.status == model.RunWorking && run.StartedAt == nil {
			started := at
			run.StartedAt = &started
		}
		record(s.status)
		at = at.Add(time.Duration(s.minutes) * time.Minute)
	}
	if r.status.IsTerminal() {
		finished := at
		run.FinishedAt = &finished
		record(r.status)
	}
	if r.usage.Recorded() {
		raw, err := json.Marshal(r.usage)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(run.RunDir, usage.FileName), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.CreateRun(run); err != nil {
		t.Fatal(err)
	}
}

func morning(daysAgo int) time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day()-daysAgo, 9, 0, 0, 0, time.Local)
}

func weekOfRuns() []tracedRun {
	working, blocked, idle, queued, finished := model.RunWorking, model.RunBlocked, model.RunIdle, model.RunQueued, model.RunFinished
	return []tracedRun{
		{"run-a", "local", "claude", "1", "Faster search", morning(4), []tracedStep{{queued, 5}, {working, 120}, {blocked, 60}, {working, 60}}, finished, usage.Usage{}},
		{"run-b", "mac-studio", "claude", "2", "Dark mode", morning(4).Add(time.Hour), []tracedStep{{working, 90}, {idle, 30}}, finished, usage.Usage{Input: 900_000, Output: 100_000, CacheRead: 20_000_000, CostUSD: 12.5}},
		{"run-c", "mac-studio", "codex", "1", "Faster search", morning(3), []tracedStep{{working, 1}}, model.RunFailed, usage.Usage{Input: 2000, Output: 500}},
		{"run-d", "offline-box", "agy", "3", "Map view", morning(2), []tracedStep{{working, 45}}, finished, usage.Usage{}},
		{"run-e", "", "claude", "4", "Never placed", morning(2), []tracedStep{{queued, 30}}, model.RunCancelled, usage.Usage{}},
	}
}

func openTraceModel(t *testing.T, w, h int, runs ...tracedRun) *Model {
	t.Helper()
	m, _, _, st := newTestHarnessModel(t)
	for _, r := range runs {
		addTracedRun(t, st, r)
	}
	m.loadRunsFromStore()
	m.hosts = []model.HostMetrics{
		{Alias: "local", Host: "local", IsLocal: true, Verdict: "free"},
		{Alias: "mac-studio", Host: "mac-studio", Verdict: "busy"},
		{Alias: "offline-box", Host: "offline-box", Verdict: "unreachable"},
	}
	m.width, m.height = w, h
	m.activePane, m.mainTab = paneMain, tabHistory
	m.clampAgentCursor()
	readTrace(t, m, "t")
	return m
}

func readTrace(t *testing.T, m *Model, key string) {
	t.Helper()
	cmd := sendKey(m, key)
	if cmd == nil || !m.traceOpen() {
		t.Fatalf("%s did not open the trace: %s", key, m.toastText)
	}
	m.Update(cmd())
}

func traceRow(t *testing.T, m *Model, text string) string {
	t.Helper()
	list, _, _ := strings.Cut(viewText(m), "\n "+strings.Repeat("─", 10)+strings.Repeat("─", m.width-12)+"\n ✓")
	for _, line := range strings.Split(list, "\n")[3:] {
		if strings.Contains(line, text) {
			return line
		}
	}
	t.Fatalf("no row with %q in:\n%s", text, viewText(m))
	return ""
}

func TestTraceShowsWhereAndHowLongAtEverySize(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {120, 40}, {200, 60}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := openTraceModel(t, size[0], size[1], weekOfRuns()...)
			lines := strings.Split(viewRaw(m), "\n")
			if len(lines) != size[1] {
				t.Fatalf("%d lines, want %d", len(lines), size[1])
			}
			for i, line := range lines {
				if width := lipgloss.Width(line); width > size[0] {
					t.Fatalf("line %d is %d wide: %q", i, width, xansi.Strip(line))
				}
			}
			view := viewText(m)
			order := []string{"local  1 run", "mac-studio  2 runs", "offline-box  1 run  unreachable", "no machine yet  1 run"}
			last := -1
			for _, group := range order {
				at := strings.Index(view, group)
				if at <= last {
					t.Fatalf("group %q is missing or out of order:\n%s", group, view)
				}
				last = at
			}
			first := traceRow(t, m, "Faster")
			if !strings.Contains(first, "3h 00m") || !strings.Contains(first, "▇") || !strings.Contains(first, "─") {
				t.Errorf("the first run should show 3h of work and its wait: %q", first)
			}
			if short := traceRow(t, m, "✗"); strings.Count(short, "▇") != 1 || !strings.Contains(short, "1m") {
				t.Errorf("a one minute run should still be visible: %q", short)
			}
			if never := traceRow(t, m, "Never"); strings.Contains(never, "▇") || !strings.Contains(never, "·") {
				t.Errorf("a run that never started has no bar: %q", never)
			}
			if !strings.Contains(view, "╱") {
				t.Errorf("the nights are not marked as skipped:\n%s", view)
			}
			if t.Failed() {
				t.Log(view)
			}
		})
	}
}

func TestTraceOverlappingRunsShareTheTimeAxis(t *testing.T) {
	m := openTraceModel(t, 200, 60, weekOfRuns()...)
	column := func(row string) int {
		before, _, _ := strings.Cut(row, "▇")
		return lipgloss.Width(before)
	}
	first, second := traceRow(t, m, "Faster"), traceRow(t, m, "Dark")
	if a, b := column(first), column(second); a >= b || b >= a+strings.Count(first, "▇") {
		t.Fatalf("a run that starts an hour later should begin under the first one's bar:\n%s\n%s", first, second)
	}
}

func TestTraceDetailsTellWorkFromWaiting(t *testing.T) {
	m := openTraceModel(t, 120, 40, weekOfRuns()...)
	sendKey(m, "g")
	view := flatText(viewText(m))
	if want := "▇ 3h 00m working ─ 1h 00m waiting for you · 5m queued"; !strings.Contains(view, want) {
		t.Errorf("missing %q", want)
	}
	if strings.Contains(view, "read from cache") {
		t.Error("a run without recorded usage shows numbers")
	}
	sendKey(m, "j")
	view = flatText(viewText(m))
	if want := "1.0M tokens 20.0M read from cache $12.50 at API prices, recorded by claude"; !strings.Contains(view, want) {
		t.Errorf("missing %q", want)
	}
	if t.Failed() {
		t.Log(view)
	}
}

func TestTraceNumbersAreLeftOutWhenNobodyRecordedThem(t *testing.T) {
	m := openTraceModel(t, 120, 40, weekOfRuns()...)
	header := traceRow(t, m, "worked  tokens")
	if !strings.Contains(header, "cost") {
		t.Fatalf("missing the cost column: %q", header)
	}
	if total := traceRow(t, m, "mac-studio  2 runs"); !strings.Contains(total, "1.0M") || !strings.Contains(total, "≥$12.50") {
		t.Errorf("the total should say that one cost is missing: %q", total)
	}
	if failed := traceRow(t, m, "✗"); !strings.Contains(failed, "3K") && !strings.Contains(failed, "2K") || strings.Contains(failed, "$") {
		t.Errorf("a harness without prices has no cost: %q", failed)
	}
	runs := weekOfRuns()
	quiet := openTraceModel(t, 120, 40, runs[0], runs[3])
	if view := viewText(quiet); strings.Contains(view, "tokens") || strings.Contains(view, "cost") {
		t.Errorf("columns without any number are shown:\n%s", view)
	}
}

func TestTraceBarsHaveTheColourOfTheResult(t *testing.T) {
	m := openTraceModel(t, 120, 40, weekOfRuns()...)
	st := m.styles
	bar := func(id string, selected bool) lipgloss.Style {
		s := m.traceScreen(m.computeLayout())
		traced, ok := s.runAt(s.lineOf(id))
		if !ok {
			t.Fatalf("%s is not in the trace", id)
		}
		for _, seg := range m.traceBar(s, traced, selected) {
			if strings.Contains(seg.text, "▇") {
				return seg.style
			}
		}
		t.Fatalf("%s has no bar", id)
		return lipgloss.Style{}
	}
	for id, status := range map[string]model.RunStatus{"run-a": model.RunFinished, "run-c": model.RunFailed} {
		for _, selected := range []bool{false, true} {
			if got, want := bar(id, selected).GetForeground(), st.statusStyle(status).GetForeground(); got != want {
				t.Errorf("%s (selected: %v) is %v, want the colour of %s %v", id, selected, got, status, want)
			}
		}
	}
}

func TestTraceGroupsByIssueAndAgent(t *testing.T) {
	m := openTraceModel(t, 120, 40, weekOfRuns()...)
	sendKey(m, "tab")
	if row := traceRow(t, m, "gh#1 Faster search  2 runs"); !strings.Contains(row, "3h 01m") {
		t.Errorf("both runs of the issue should add up: %q", row)
	}
	traceRow(t, m, "mac-studio · codex")
	sendKey(m, "tab")
	traceRow(t, m, "claude  3 runs")
	traceRow(t, m, "agy  1 run")
	sendKey(m, "tab")
	traceRow(t, m, "mac-studio  2 runs")
}

func TestTraceMovesThroughTimeAndSkipsEmptyStretches(t *testing.T) {
	old := tracedRun{"run-old", "local", "claude", "9", "Long ago", morning(60), []tracedStep{{model.RunWorking, 30}}, model.RunFinished, usage.Usage{}}
	m := openTraceModel(t, 120, 40, append(weekOfRuns(), old)...)
	if strings.Contains(viewText(m), "Long ago") {
		t.Fatal("a run of two months ago is in the last 7 days")
	}
	sendKey(m, "h")
	if traceRow(t, m, "Long ago"); m.trace.selected != "run-old" {
		t.Fatalf("selected %q", m.trace.selected)
	}
	sendKey(m, "h")
	if m.toastText != "No earlier runs" {
		t.Fatalf("toast %q", m.toastText)
	}
	sendKey(m, "l")
	traceRow(t, m, "Faster")
	for range len(traceRanges) {
		sendKey(m, "-")
	}
	traceRow(t, m, "Long ago")
	traceRow(t, m, "Faster")
	for range len(traceRanges) {
		sendKey(m, "+")
	}
	if view := viewText(m); !strings.Contains(view, "1 day") || !strings.Contains(view, runTitle(selectedTraceRun(t, m))) {
		t.Fatalf("zooming in lost the selected run:\n%s", view)
	}
}

func selectedTraceRun(t *testing.T, m *Model) model.Run {
	t.Helper()
	run, ok := m.findRunByID(m.trace.selected)
	if !ok {
		t.Fatalf("nothing is selected in the trace")
	}
	return run
}

func TestTraceOpensOnlyFromHistoryAndLeadsBack(t *testing.T) {
	m := openTraceModel(t, 120, 40, weekOfRuns()...)
	sendKey(m, "g")
	sendKey(m, "enter")
	if m.runDetail == nil || m.runDetail.run.ID != "run-a" || !strings.Contains(viewText(m), "Trace › Run gh#1") {
		t.Fatalf("enter should open the run detail:\n%s", viewText(m))
	}
	sendKey(m, "esc")
	if !m.traceOpen() {
		t.Fatal("esc in the run detail should lead back to the trace")
	}
	if hints := strings.Split(viewText(m), "\n")[0]; !strings.Contains(hints, "list t") || strings.Contains(hints, "esc") {
		t.Fatalf("the trace should name t as the way to the list: %q", hints)
	}
	if sendKey(m, "esc"); !m.traceOpen() {
		t.Fatal("esc should not leave the trace")
	}
	sendKey(m, "t")
	run, ok := m.selectedRun()
	if m.traceOpen() || !m.isHistoryTab() || !ok || run.ID != "run-a" {
		t.Fatalf("t should switch to run-a in the list, got %q", run.ID)
	}
	if hints := strings.Split(viewText(m), "\n")[0]; !strings.Contains(hints, "trace t") {
		t.Fatalf("the list should name t as the way to the trace: %q", hints)
	}
	readTrace(t, m, "t")
	sendKey(m, "q")
	if m.trace != nil || m.isHistoryTab() {
		t.Fatal("another tab should close the trace")
	}
	if cmd := sendKey(m, "t"); cmd != nil || m.trace != nil {
		t.Fatal("t opens the trace outside History")
	}
}

func TestTraceWithoutRuns(t *testing.T) {
	m := openTraceModel(t, 80, 24)
	if view := flatText(viewText(m)); !strings.Contains(view, traceNoRunsText) || strings.Contains(view, "worked") {
		t.Fatalf("unexpected empty trace:\n%s", viewText(m))
	}
	for _, key := range []string{"j", "k", "g", "G", "h", "l", "+", "-", "tab", "enter"} {
		sendKey(m, key)
		if !m.traceOpen() {
			t.Fatalf("%s closed the empty trace", key)
		}
	}
}

func TestTraceFollowsALiveRun(t *testing.T) {
	live := tracedRun{"run-live", "local", "claude", "5", "Still going", time.Now().Add(-90 * time.Minute), []tracedStep{{model.RunWorking, 0}}, model.RunWorking, usage.Usage{}}
	m := openTraceModel(t, 120, 40, live)
	view := viewText(m)
	if row := traceRow(t, m, "Still"); !strings.Contains(row, "1h 30m") || !strings.Contains(view, "to now") || !strings.Contains(view, "now    worked") {
		t.Fatalf("a live run should reach now:\n%s", view)
	}
	if cmd := m.handleTraceTick(traceTickMsg{view: m.trace}); cmd == nil {
		t.Fatal("the open trace should keep reading live runs")
	} else if msg, ok := cmd().(traceReadMsg); !ok || len(msg.runs) != 1 {
		t.Fatal("only the live run should be read again")
	}
}

func TestTraceSelectsAnotherRunWhenItsRunIsPruned(t *testing.T) {
	m := openTraceModel(t, 120, 40, weekOfRuns()...)
	gone := m.trace.selected
	m.runs = slices.DeleteFunc(m.runs, func(run model.Run) bool { return run.ID == gone })
	m.Update(m.handleTraceTick(traceTickMsg{view: m.trace})())
	if run := selectedTraceRun(t, m); run.ID == gone || !strings.Contains(viewText(m), "4 runs") {
		t.Fatalf("the pruned run is still there:\n%s", viewText(m))
	}
}

func TestTraceIgnoresResultsAfterItCloses(t *testing.T) {
	m := openTraceModel(t, 120, 40, weekOfRuns()...)
	view := m.trace
	sendKey(m, "t")
	if _, cmd := m.Update(traceReadMsg{view: view}); cmd != nil || m.trace != nil {
		t.Fatal("a late read kept the closed trace alive")
	}
	if _, cmd := m.Update(traceTickMsg{view: view}); cmd != nil {
		t.Fatal("a closed trace keeps ticking")
	}
}

func TestTraceKeepsTheSelectionVisible(t *testing.T) {
	var runs []tracedRun
	for i := range 40 {
		host := []string{"local", "mac-studio"}[i%2]
		runs = append(runs, tracedRun{fmt.Sprintf("run-%02d", i), host, "claude", fmt.Sprint(100 + i), fmt.Sprintf("Task %02d", i), morning(3).Add(time.Duration(i) * time.Minute), []tracedStep{{model.RunWorking, 20}}, model.RunFinished, usage.Usage{}})
	}
	for _, size := range [][2]int{{80, 24}, {60, 14}, {120, 40}} {
		m := openTraceModel(t, size[0], size[1], runs...)
		sendKey(m, "g")
		for step := range 90 {
			if step == 45 {
				sendKey(m, "G")
			}
			run := selectedTraceRun(t, m)
			row := traceRow(t, m, "gh#"+run.IssueID)
			group := model.HostDisplayName(run.AssignedHost, m.hosts)
			if !strings.Contains(viewText(m), group+"  20 runs") {
				t.Fatalf("%v: the group of %q is not named:\n%s", size, row, viewText(m))
			}
			if step < 45 {
				sendKey(m, "j")
			} else {
				sendKey(m, "k")
			}
		}
	}
}

func TestTraceKeysCanBeChanged(t *testing.T) {
	m := openTraceModel(t, 120, 40, weekOfRuns()...)
	useKeys(t, m, "[keys.trace]\n\"w\" = \"trace_group\"\ntab = \"no_op\"\n")
	if !strings.Contains(viewText(m), "by machine  w") {
		t.Fatalf("the hint does not follow the key:\n%s", viewText(m))
	}
	sendKey(m, "w")
	if m.trace.group != traceByIssue {
		t.Fatal("w does not change the grouping")
	}
}

func TestTraceIsInTheCommandListOfHistoryOnly(t *testing.T) {
	m := openTraceModel(t, 120, 40, weekOfRuns()...)
	has := func() bool {
		sendKey(m, ":")
		entries := m.paletteEntries()
		sendKey(m, "esc")
		return slices.ContainsFunc(entries, func(entry paletteEntry) bool { return entry.id == string(cmdTrace) })
	}
	if has() {
		t.Error("the open trace offers itself")
	}
	sendKey(m, "t")
	if !has() {
		t.Error("History does not offer the trace")
	}
	sendKey(m, "q")
	if has() {
		t.Error("the trace is offered outside History")
	}
}

func TestTraceTokenAndCostText(t *testing.T) {
	for n, want := range map[int64]string{0: "", 950: "950", 1500: "2K", 999_499: "999K", 999_500: "1.0M", 12_340_000: "12.3M", 99_950_000: "100M"} {
		if got := tokenText(n); got != want {
			t.Errorf("tokenText(%d) = %q, want %q", n, got, want)
		}
	}
	for usd, want := range map[float64]string{0: "", 0.004: "<$0.01", 3.456: "$3.46", 1234.5: "$1234"} {
		if got := costText(usd); got != want {
			t.Errorf("costText(%v) = %q, want %q", usd, got, want)
		}
	}
	if glyph, _ := traceMark(trace.Working); glyph == "" {
		t.Error("work has no mark")
	}
}
