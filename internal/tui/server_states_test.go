package tui

import (
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/model"
	xansi "github.com/charmbracelet/x/ansi"
)

func TestSidebarShowsTheServerLink(t *testing.T) {
	m, _, _, _ := newTestHarnessModel(t)
	cases := []struct {
		host model.HostMetrics
		want []string
	}{
		{model.HostMetrics{Alias: "server1", Link: "ready", Verdict: "free", ActiveRuns: 2, MaxRuns: 5, QueuedRuns: 1}, []string{"free", "2/5 runs", "1 queued"}},
		{model.HostMetrics{Alias: "server1", Link: "ready", Verdict: "unknown", MaxRuns: 3, Reason: "configured (rex)"}, []string{"ready", "0/3 runs"}},
		{model.HostMetrics{Alias: "server1", Link: "offline", Verdict: "free", ActiveRuns: 2}, []string{"offline", "2 runs"}},
		{model.HostMetrics{Alias: "server1", Link: "needs-update", Verdict: "free"}, []string{"needs-update"}},
		{model.HostMetrics{Alias: "worker1", Link: model.LinkNotSetUp, Verdict: "free", CPUPct: 8}, []string{"not set up", "takes no runs"}},
	}
	for _, tc := range cases {
		lines := m.renderSidebarHost(tc.host, 20)
		plain := xansi.Strip(strings.Join(lines, "\n"))
		for _, want := range tc.want {
			if !strings.Contains(plain, want) {
				t.Errorf("%s: missing %q:\n%s", tc.host.Link, want, plain)
			}
		}
		if strings.Contains(plain, "configured") {
			t.Errorf("%s: a server is not just configured:\n%s", tc.host.Link, plain)
		}
		for _, line := range lines {
			if lipgloss.Width(line) > 20 {
				t.Errorf("%s: line wider than the sidebar: %q", tc.host.Link, line)
			}
		}
	}
}

func TestRunOnAnOfflineServerSaysWhereItWasLastSeen(t *testing.T) {
	now := time.Now()
	since := now.Add(-2 * time.Minute)
	run := model.Run{Owner: "server1", AssignedHost: "server1", Status: model.RunDisconnected, StatusMsg: "server1 is offline · last seen working", DisconnectedAt: &since}
	if got := formatDisconnectedRunMessage(run, now); got != "server1 is offline · last seen working (2m)" {
		t.Fatalf("unexpected message %q", got)
	}
}
