package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

func TestComputeLayoutNeverSubstitutesDimensions(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	for _, sz := range []struct{ w, h int }{{31, 12}, {30, 7}, {80, 24}, {60, 14}, {32, 8}} {
		m.width = sz.w
		m.height = sz.h
		lay := m.computeLayout()
		if lay.width != sz.w || lay.height != sz.h {
			t.Fatalf("%dx%d: computeLayout substituted %dx%d", sz.w, sz.h, lay.width, lay.height)
		}
	}
}

func TestMinimumTerminalContractShowsOnlyCenteredMessage(t *testing.T) {
	for _, sz := range []struct{ w, h int }{{31, 12}, {30, 7}, {31, 20}, {80, 7}} {
		m, _, _, _ := newTestHarnessModel(t)
		m.width = sz.w
		m.height = sz.h
		out := xansi.Strip(m.render())
		lines := strings.Split(out, "\n")
		if len(lines) != sz.h {
			t.Fatalf("%dx%d: expected %d lines, got %d:\n%s", sz.w, sz.h, sz.h, len(lines), out)
		}
		for _, line := range lines {
			if lipgloss.Width(line) > sz.w {
				t.Fatalf("%dx%d: line width %d > %d: %q", sz.w, sz.h, lipgloss.Width(line), sz.w, line)
			}
		}
		nonBlank := 0
		for _, line := range lines {
			if strings.TrimSpace(line) != "" {
				nonBlank++
			}
		}
		if nonBlank != 1 {
			t.Fatalf("%dx%d: expected one centered message line, got %d:\n%s", sz.w, sz.h, nonBlank, out)
		}
		if !strings.Contains(out, "terminal too small") || !strings.Contains(out, "32x8") {
			t.Fatalf("%dx%d: missing minimum copy:\n%s", sz.w, sz.h, out)
		}
	}
}

func TestOverlayTabBarFitsWidth(t *testing.T) {
	st := defaultStyles()
	items := []tabItem{
		{label: "project"}, {label: "harnesses"}, {label: "tools", badge: true},
		{label: "connectors"}, {label: "workflow"}, {label: "about", active: true},
	}
	for width := 8; width <= 80; width++ {
		bar := renderOverlayTabBar(st, items, width)
		if w := lipgloss.Width(bar); w > width {
			t.Fatalf("width %d: tab bar display width %d: %q", width, w, xansi.Strip(bar))
		}
	}
}

func TestSettingsTabsFitAt60ColumnsWithoutWrapping(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 60
	m.height = 20
	m.selectProjectByName("alpha")
	m.openSettings()
	m.settingsModal.tab = settingsTabAbout
	out := xansi.Strip(m.render())
	wantTabs := []string{"project", "harnesses", "tools", "connectors", "workflow", "about"}
	foundTabRow := false
	for _, line := range strings.Split(out, "\n") {
		allPresent := true
		for _, label := range wantTabs {
			if !strings.Contains(line, label) {
				allPresent = false
				break
			}
		}
		if allPresent {
			foundTabRow = true
			break
		}
	}
	if !foundTabRow {
		t.Fatalf("expected all 6 settings tabs %v on one line at 60 columns:\n%s", wantTabs, out)
	}
}

func TestOverlayUnboundedHeightShowsFullBodyWithoutTruncation(t *testing.T) {
	st := defaultStyles()
	body := []string{
		"line-01", "line-02", "line-03", "line-04",
		"line-05", "line-06", "line-07", "line-08",
		"line-09", "line-10", "line-11", "line-12",
	}
	status := []string{"status-1", "status-2"}
	out := xansi.Strip(renderOverlayFrame(st, overlaySpec{
		title:        "unbounded",
		body:         body,
		statusLines:  status,
		minBodyLines: 4,
		boxWidth:     40,
		maxHeight:    0,
	}))
	for _, want := range append(append([]string(nil), body...), status...) {
		if !strings.Contains(out, want) {
			t.Fatalf("expected unbounded overlay to include %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "↕ lines") {
		t.Fatalf("expected unbounded overlay not to truncate body:\n%s", out)
	}
}

func TestOverlayActionBarTruncatesToInnerWidthWithoutWrapping(t *testing.T) {
	st := defaultStyles()
	const boxWidth = 36
	const maxHeight = 14
	out := xansi.Strip(renderOverlayFrame(st, overlaySpec{
		title:        "Rex is not answering",
		body:         []string{"body line"},
		hint:         "enter/x close · esc cancel",
		primaryLabel: " enter keep the worktree and close the run ",
		cancelLabel:  " esc cancel ",
		minBodyLines: 4,
		boxWidth:     boxWidth,
		maxHeight:    maxHeight,
	}))
	lines := strings.Split(out, "\n")
	if len(lines) > maxHeight {
		t.Fatalf("overlay height %d exceeds maxHeight %d:\n%s", len(lines), maxHeight, out)
	}
	leftCol, rightCol := -1, -1
	for i, line := range lines {
		if w := lipgloss.Width(line); w > boxWidth {
			t.Fatalf("line %d width %d exceeds boxWidth %d: %q", i, w, boxWidth, line)
		}
		l := strings.IndexAny(line, "┌│└")
		r := strings.LastIndexAny(line, "┐│┘")
		if l < 0 || r < 0 {
			t.Fatalf("line %d missing border characters: %q", i, line)
		}
		lc := lipgloss.Width(line[:l])
		rc := lipgloss.Width(line[:r])
		if leftCol < 0 {
			leftCol, rightCol = lc, rc
			continue
		}
		if lc != leftCol || rc != rightCol {
			t.Fatalf("line %d border misaligned (left=%d right=%d want %d/%d):\n%s", i, lc, rc, leftCol, rightCol, out)
		}
	}
}

func TestOverlayBorderIntegrityAtMinimumWidth(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.width = 60
	m.height = 20
	m.openSettings()
	m.settingsModal.tab = settingsTabConnectors
	out := xansi.Strip(m.render())
	lines := strings.Split(out, "\n")
	var leftCol, rightCol = -1, -1
	for i, line := range lines {
		l := strings.IndexRune(line, '┌')
		if l < 0 {
			l = strings.IndexRune(line, '│')
		}
		if l < 0 {
			l = strings.IndexRune(line, '└')
		}
		r := strings.LastIndexAny(line, "┐│┘")
		if l < 0 || r < 0 {
			continue
		}
		lc := lipgloss.Width(line[:l])
		rc := lipgloss.Width(line[:r])
		if leftCol < 0 {
			leftCol, rightCol = lc, rc
			continue
		}
		if lc != leftCol || rc != rightCol {
			t.Fatalf("line %d border shifted: left=%d right=%d want %d/%d:\n%s", i, lc, rc, leftCol, rightCol, out)
		}
	}
	if leftCol < 0 {
		t.Fatalf("expected overlay border:\n%s", out)
	}
}

func TestLayoutDetailPaneReservesIndicatorRowAndShowsLastLine(t *testing.T) {
	st := defaultStyles()
	body := []string{"line1", "line2", "line3", "line4", "line5", "LAST_LINE"}
	scroll := 999
	lines, _ := layoutDetailPane(st, 40, 5, []string{"header"}, body, &scroll)
	plain := xansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "LAST_LINE") {
		t.Fatalf("LAST_LINE hidden at max scroll (scroll=%d):\n%s", scroll, plain)
	}
	if strings.Contains(plain, "line1") {
		t.Fatalf("expected max scroll to hide first line:\n%s", plain)
	}
	if !strings.Contains(plain, "↕ lines") {
		t.Fatalf("expected scroll indicator:\n%s", plain)
	}
	if len(lines) != 5 {
		t.Fatalf("expected height 5, got %d", len(lines))
	}
}

func TestRenderScrolledColumnReservesIndicatorRowAndShowsLastLine(t *testing.T) {
	st := defaultStyles()
	lines := []string{"line1", "line2", "line3", "line4", "line5", "LAST_LINE"}
	out, scroll := renderScrolledColumn(lines, 999, 5, st)
	plain := xansi.Strip(strings.Join(out, "\n"))
	if !strings.Contains(plain, "LAST_LINE") {
		t.Fatalf("LAST_LINE hidden at max scroll (scroll=%d):\n%s", scroll, plain)
	}
	if !strings.Contains(plain, "↕") {
		t.Fatalf("expected scroll indicator:\n%s", plain)
	}
	if len(out) != 5 {
		t.Fatalf("expected height 5, got %d", len(out))
	}
}

func TestSidebarHostShowsRunCountBeforeTruncatingMetrics(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	host := model.HostMetrics{Alias: "pro16", Verdict: "busy", CPUPct: 18, MemPct: 45, ActiveRuns: 1}
	lines := m.renderSidebarHost(host, 20)
	plain := xansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "1 run") {
		t.Fatalf("expected run count preserved at 20 columns:\n%s", plain)
	}
	if strings.Index(plain, "1 run") > strings.Index(plain, "CPU") && strings.Contains(plain, "CPU") {
		t.Fatalf("expected run count before CPU/MEM:\n%s", plain)
	}
}

func TestSidebarHostsShowMoreIndicatorWhenCapped(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.hosts = nil
	for i := 0; i < 8; i++ {
		m.hosts = append(m.hosts, model.HostMetrics{Alias: "host", Verdict: "busy", ActiveRuns: 1})
	}
	lines := m.renderSidebarHosts(20, 9)
	if len(lines) > 9 {
		t.Fatalf("expected <= 9 host rows, got %d", len(lines))
	}
	plain := xansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "+") || !strings.Contains(plain, "more hosts") {
		t.Fatalf("expected +N more hosts indicator:\n%s", plain)
	}
}

func TestSidebarHostSuppressesZeroMetricsAndShowsReason(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	cases := []struct {
		name string
		host model.HostMetrics
		want string
	}{
		{
			name: "unreachable",
			host: model.HostMetrics{Alias: "pro16", Verdict: "unreachable", Reason: "unreachable"},
			want: "unreachable",
		},
		{
			name: "unknown configured",
			host: model.HostMetrics{Alias: "studio", Verdict: "unknown", Reason: "configured (rex)"},
			want: "configured",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plain := xansi.Strip(strings.Join(m.renderSidebarHost(tc.host, 30), "\n"))
			if !strings.Contains(plain, tc.want) {
				t.Fatalf("expected reason %q:\n%s", tc.want, plain)
			}
			if strings.Contains(plain, "CPU 0%") || strings.Contains(plain, "MEM 0%") || strings.Contains(plain, "0% cpu") {
				t.Fatalf("expected zero metrics suppressed:\n%s", plain)
			}
		})
	}
}

func TestApplySnapshotTreatsEmptyHostListAsAuthoritative(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	m.hosts = []model.HostMetrics{{Alias: "stale", Verdict: "free"}}
	m.applySnapshot(&ipc.StateSnapshot{})
	if len(m.hosts) != 0 {
		t.Fatalf("expected empty host snapshot to clear stale hosts, got %+v", m.hosts)
	}
}
