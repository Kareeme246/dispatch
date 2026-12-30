package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

type fakeJob struct {
	events     []serverEvent
	interrupts int
}

func (j *fakeJob) Next() serverEvent {
	event := j.events[0]
	j.events = j.events[1:]
	return event
}

func (j *fakeJob) Interrupt() { j.interrupts++ }

type fakeLauncher struct {
	calls [][]string
	jobs  []*fakeJob
	err   error
}

func (l *fakeLauncher) Launch(args []string) (serverJob, error) {
	l.calls = append(l.calls, args)
	if l.err != nil {
		return nil, l.err
	}
	job := &fakeJob{}
	l.jobs = append(l.jobs, job)
	return job, nil
}

type serverFixture struct {
	m        *Model
	launcher *fakeLauncher
	copied   []string
}

func newServerFixture(t *testing.T, local string, hosts ...model.HostMetrics) *serverFixture {
	t.Helper()
	m, _, _, _ := newTestHarnessModel(t)
	f := &serverFixture{m: m, launcher: &fakeLauncher{}}
	m.servers.launcher = f.launcher
	m.version = local
	m.width, m.height = 120, 34
	m.copyText = func(text string) tea.Cmd {
		f.copied = append(f.copied, text)
		return nil
	}
	if err := m.cfg.Update(func(c *config.Config) {
		c.Hosts = nil
		for _, h := range hosts {
			c.Hosts = append(c.Hosts, config.HostConfig{Alias: h.Alias, Transport: "rex", RexHost: h.Alias, Server: h.Link != model.LinkNotSetUp})
		}
	}); err != nil {
		t.Fatal(err)
	}
	m.hosts = []model.HostMetrics{{Alias: "local", IsLocal: true}}
	for _, h := range hosts {
		if h.Link != "" {
			m.hosts = append(m.hosts, h)
		}
	}
	return f
}

func (f *serverFixture) openSettingsServers(t *testing.T) {
	t.Helper()
	sendKey(f.m, ",")
	f.m.settingsModal.tab = settingsTabWorkflow
	f.m.settingsModal.workflow.cursor = workflowRowServers
	sendKey(f.m, "enter")
	if !f.m.settingsModal.workflow.serversOpen {
		t.Fatal("servers view did not open")
	}
}

func (f *serverFixture) openOnboardingServers() {
	f.m.onboardingModal = f.m.newOnboarding()
	f.m.onboardingModal.step = onboardStepServers
}

func (f *serverFixture) deliver(t *testing.T, cmd tea.Cmd, event serverEvent) tea.Cmd {
	t.Helper()
	if cmd == nil {
		t.Fatal("no command is waiting for the server action")
	}
	job := f.launcher.jobs[len(f.launcher.jobs)-1]
	job.events = append(job.events, event)
	_, next := f.m.Update(cmd())
	return next
}

func (f *serverFixture) args(verb, target string) []string {
	return []string{"server", verb, target, "--json", "--base-dir", f.m.cfg.BaseDir}
}

func serverView(m *Model) string { return flattened(viewText(m)) }

func flattened(view string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(view, "│", " ")), " ")
}

func readyHost(alias, version string) model.HostMetrics {
	return model.HostMetrics{Alias: alias, Link: "ready", Version: version, MaxRuns: 3}
}

func linkedHost(alias, link, version string) model.HostMetrics {
	return model.HostMetrics{Alias: alias, Link: link, Version: version, MaxRuns: 3}
}

func TestServerRowsShowVersionAndState(t *testing.T) {
	const local = "v0.6.0"
	cases := []struct {
		name  string
		local string
		host  model.HostMetrics
		want  string
		style func(styles) lipgloss.Style
	}{
		{"current", local, readyHost("worker1", local), "v0.6.0 · ready (0/3)", func(s styles) lipgloss.Style { return s.overlayLine }},
		{"older", local, readyHost("worker1", "v0.5.0"), "v0.5.0 → v0.6.0 · ready (0/3)", func(s styles) lipgloss.Style { return s.overlayWarn }},
		{"needs update", local, linkedHost("worker1", "needs-update", "v0.5.0"), "v0.5.0 → v0.6.0 · needs update", func(s styles) lipgloss.Style { return s.overlayWarn }},
		{"needs update without a version", local, linkedHost("worker1", "needs-update", ""), "needs update", func(s styles) lipgloss.Style { return s.overlayWarn }},
		{"development build", "v0.6.0-1-ge3fcfd8", readyHost("worker1", local), "v0.6.0 → v0.6.0-1-ge3fcfd8 · ready (0/3)", func(s styles) lipgloss.Style { return s.overlayMuted }},
		{"local dev suffix", "0.1.0-dev", readyHost("worker1", local), "v0.6.0 → 0.1.0-dev · ready (0/3)", func(s styles) lipgloss.Style { return s.overlayMuted }},
		{"remote dev suffix", local, readyHost("worker1", "0.1.0-dev"), "0.1.0-dev → v0.6.0 · ready (0/3)", func(s styles) lipgloss.Style { return s.overlayMuted }},
		{"remote release dev suffix", local, readyHost("worker1", "v0.6.0-dev"), "v0.6.0-dev → v0.6.0 · ready (0/3)", func(s styles) lipgloss.Style { return s.overlayMuted }},
		{"local pseudo version", "v0.6.1-0.20261229120000-a683850deeba", readyHost("worker1", local), "v0.6.0 → dev a683850 · ready (0/3)", func(s styles) lipgloss.Style { return s.overlayMuted }},
		{"remote pseudo version", local, readyHost("worker1", "v0.6.1-0.20261229120000-a683850deeba"), "dev a683850 → v0.6.0 · ready (0/3)", func(s styles) lipgloss.Style { return s.overlayMuted }},
		{"newer", local, readyHost("worker1", "v0.7.0"), "v0.7.0 · ready (0/3) · newer than this machine", func(s styles) lipgloss.Style { return s.overlayMuted }},
		{"older than a build on the next release", "v0.7.0-2-gabc1234", readyHost("worker1", local), "v0.6.0 → v0.7.0-2-gabc1234 · ready (0/3)", func(s styles) lipgloss.Style { return s.overlayWarn }},
		{"connecting", local, linkedHost("worker1", "connecting", local), "v0.6.0 · connecting", func(s styles) lipgloss.Style { return s.overlayWarn }},
		{"offline", local, linkedHost("worker1", "offline", "v0.5.0"), "v0.5.0 · offline", func(s styles) lipgloss.Style { return s.overlayErr }},
		{"not set up", local, model.HostMetrics{Alias: "worker1", Link: model.LinkNotSetUp}, "not set up", func(s styles) lipgloss.Style { return s.overlayMuted }},
		{"no live data", local, model.HostMetrics{Alias: "worker1"}, "state unknown", func(s styles) lipgloss.Style { return s.overlayMuted }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newServerFixture(t, tc.local, tc.host)
			f.openSettingsServers(t)
			f.m.settingsModal.workflow.serverCursor = 1
			if view := serverView(f.m); !strings.Contains(view, "worker1 "+tc.want) {
				t.Fatalf("want %q:\n%s", tc.want, viewText(f.m))
			}
			if styled := tc.style(f.m.styles).Render(tc.want); !strings.Contains(viewRaw(f.m), styled) {
				t.Fatalf("%q is not in the expected tone", tc.want)
			}
		})
	}
}

func TestServerRowsFollowTheLiveState(t *testing.T) {
	f := newServerFixture(t, "v0.6.0", readyHost("worker1", "v0.5.0"))
	f.openSettingsServers(t)
	if view := serverView(f.m); !strings.Contains(view, "v0.5.0 → v0.6.0") {
		t.Fatalf("view:\n%s", view)
	}
	f.m.hosts = []model.HostMetrics{{Alias: "worker1", Link: "offline", LinkDetail: "rex: no such host", Version: "v0.6.0"}}
	view := serverView(f.m)
	for _, want := range []string{"v0.6.0 · offline", "rex: no such host"} {
		if !strings.Contains(view, want) {
			t.Fatalf("want %q while the dialog is open:\n%s", want, view)
		}
	}
	f.m.daemonTried, f.m.daemonOnline = true, false
	if view := serverView(f.m); !strings.Contains(view, "worker1 state unknown") {
		t.Fatalf("a stopped daemon leaves no live data:\n%s", view)
	}
}

func TestWorkflowTabWarnsAboutServersBehind(t *testing.T) {
	f := newServerFixture(t, "v0.6.0",
		readyHost("worker1", "v0.5.0"),
		linkedHost("worker2", "needs-update", "v0.4.0"),
		readyHost("worker3", "v0.7.0"),
		linkedHost("worker4", "offline", "v0.5.0"),
		readyHost("worker5", "v0.6.0"),
	)
	sendKey(f.m, ",")
	f.m.settingsModal.tab = settingsTabWorkflow
	badge := func() bool {
		items := f.m.settingsModal.settingsTabItems()
		return items[slices.IndexFunc(items, func(i tabItem) bool { return i.label == "workflow" })].badge
	}
	if view := serverView(f.m); !strings.Contains(view, "5 servers · 2 behind v0.6.0") || !strings.Contains(view, "● workflow") {
		t.Fatalf("view:\n%s", viewText(f.m))
	}
	if !badge() {
		t.Fatal("workflow tab has no dot")
	}
	if !strings.Contains(viewRaw(f.m), f.m.styles.overlayWarn.Render("· 5 servers · 2 behind v0.6.0")) {
		t.Fatal("the count is not in the warning tone")
	}
	f.m.hosts = []model.HostMetrics{readyHost("worker1", "v0.6.0"), readyHost("worker2", "v0.6.0")}
	if view := serverView(f.m); strings.Contains(view, "behind") || badge() {
		t.Fatalf("nothing is behind:\n%s", view)
	}
}

func TestToolsTabWarnsAboutServersBehindWithoutFlaggingDevBuilds(t *testing.T) {
	f := newServerFixture(t, "v0.6.0",
		readyHost("worker1", "v0.5.0"),
		linkedHost("worker2", "needs-update", "v0.4.0"),
		readyHost("worker3", "v0.7.0"),
		readyHost("worker4", "0.1.0-dev"),
		readyHost("worker5", "v0.6.0-dev"),
		readyHost("worker6", "v0.6.1-0.20261229120000-a683850deeba"),
	)
	sendKey(f.m, ",")
	f.m.settingsModal.tools = nil
	f.m.settingsModal.tab = settingsTabTools
	toolsBadge := func() bool {
		items := f.m.settingsModal.settingsTabItems()
		return items[slices.IndexFunc(items, func(i tabItem) bool { return i.label == "tools" })].badge
	}
	if view := serverView(f.m); !strings.Contains(view, "6 servers · 2 behind v0.6.0 · enter to update") || !strings.Contains(view, "worker1 · v0.5.0 → v0.6.0") || !strings.Contains(view, "● tools") {
		t.Fatalf("view:\n%s", viewText(f.m))
	}
	if !f.m.settingsModal.toolsNeedAttention() || !toolsBadge() {
		t.Fatal("tools tab has no attention dot when remote servers are behind")
	}
	if !strings.Contains(viewRaw(f.m), f.m.styles.overlayWarn.Render("· 6 servers · 2 behind v0.6.0 · enter to update")) {
		t.Fatalf("behind summary is not in the warning tone:\n%s", viewText(f.m))
	}

	f.m.hosts = []model.HostMetrics{
		readyHost("worker1", "v0.6.0"),
		readyHost("worker2", "v0.6.0-1-ge3fcfd8"),
		readyHost("worker3", "v0.7.0"),
		readyHost("worker4", "0.1.0-dev"),
		readyHost("worker5", "v0.6.0-dev"),
		readyHost("worker6", "v0.6.1-0.20261229120000-a683850deeba"),
	}
	if view := serverView(f.m); strings.Contains(view, "behind") || f.m.settingsModal.toolsNeedAttention() || toolsBadge() {
		t.Fatalf("dev builds should not be flagged as behind:\n%s", viewText(f.m))
	}

	f.m.version = "0.1.0-dev"
	f.m.hosts = []model.HostMetrics{readyHost("worker1", "v0.6.0")}
	if view := serverView(f.m); strings.Contains(view, "behind") || f.m.settingsModal.toolsNeedAttention() || toolsBadge() {
		t.Fatalf("local dev build should not flag release server as behind:\n%s", viewText(f.m))
	}
}

func TestDevBuildDoesNotRefuseUpdateAsDowngrade(t *testing.T) {
	for _, tc := range []struct {
		name   string
		local  string
		remote string
	}{
		{"local dev suffix", "0.1.0-dev", "v0.6.0"},
		{"remote dev suffix", "v0.6.0", "0.1.0-dev"},
		{"local pseudo version", "v0.6.1-0.20261229120000-a683850deeba", "v0.6.0"},
		{"remote pseudo version", "v0.6.0", "v0.6.1-0.20261229120000-a683850deeba"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newServerFixture(t, tc.local, readyHost("worker1", tc.remote))
			f.openSettingsServers(t)
			sendKey(f.m, "u")
			want := [][]string{f.args("update", "worker1")}
			if !slices.EqualFunc(f.launcher.calls, want, slices.Equal) {
				t.Fatalf("started %v, want %v:\n%s", f.launcher.calls, want, viewText(f.m))
			}
		})
	}
}

func TestServerKeysStartOnlyUsefulCommands(t *testing.T) {
	const local = "v0.6.0"
	older := readyHost("worker1", "v0.5.0")
	current := readyHost("worker1", local)
	newer := readyHost("worker1", "v0.7.0")
	unset := model.HostMetrics{Alias: "worker1", Link: model.LinkNotSetUp}
	cases := []struct {
		name  string
		key   string
		hosts []model.HostMetrics
		verb  string
		all   bool
		says  string
	}{
		{name: "u older", key: "u", hosts: []model.HostMetrics{older}, verb: "update"},
		{name: "u needs update", key: "u", hosts: []model.HostMetrics{linkedHost("worker1", "needs-update", "")}, verb: "update"},
		{name: "u offline", key: "u", hosts: []model.HostMetrics{linkedHost("worker1", "offline", "v0.6.0")}, verb: "update"},
		{name: "u development build", key: "u", hosts: []model.HostMetrics{readyHost("worker1", "v0.6.0-1-ge3fcfd8")}, verb: "update"},
		{name: "u current", key: "u", hosts: []model.HostMetrics{current}, says: "worker1 already runs v0.6.0"},
		{name: "u newer", key: "u", hosts: []model.HostMetrics{newer}, says: "worker1 runs v0.7.0, newer than this machine (v0.6.0); update dispatch on this machine instead"},
		{name: "u newer and needs update", key: "u", hosts: []model.HostMetrics{linkedHost("worker1", "needs-update", "v0.7.0")}, says: "update dispatch on this machine instead"},
		{name: "u newer and offline", key: "u", hosts: []model.HostMetrics{linkedHost("worker1", "offline", "v0.7.0")}, says: "update dispatch on this machine instead"},
		{name: "u not set up", key: "u", hosts: []model.HostMetrics{unset}, says: "worker1 is not set up; press s to set it up"},
		{name: "u connecting", key: "u", hosts: []model.HostMetrics{linkedHost("worker1", "connecting", "")}, says: "worker1 is still connecting"},
		{name: "u no live data", key: "u", hosts: []model.HostMetrics{{Alias: "worker1"}}, says: "No live state for worker1 yet"},
		{name: "s not set up", key: "s", hosts: []model.HostMetrics{unset}, verb: "setup"},
		{name: "s set up", key: "s", hosts: []model.HostMetrics{older}, says: "worker1 is already set up; press u to update it"},
		{name: "enter older", key: "enter", hosts: []model.HostMetrics{older}, verb: "update"},
		{name: "enter not set up", key: "enter", hosts: []model.HostMetrics{unset}, verb: "setup"},
		{name: "enter current", key: "enter", hosts: []model.HostMetrics{current}},
		{name: "U one behind", key: "U", hosts: []model.HostMetrics{older, readyHost("worker2", local)}, verb: "update", all: true},
		{name: "U all current", key: "U", hosts: []model.HostMetrics{current, readyHost("worker2", local)}, says: "All servers already run v0.6.0"},
		{name: "U one current", key: "U", hosts: []model.HostMetrics{current}, says: "worker1 already runs v0.6.0"},
		{name: "U one newer", key: "U", hosts: []model.HostMetrics{older, readyHost("worker2", "v0.7.0")}, says: "worker2 runs v0.7.0, newer than this machine (v0.6.0), so nothing was updated"},
		{name: "U one unknown", key: "U", hosts: []model.HostMetrics{older, linkedHost("worker2", "connecting", "")}, says: "No live state for worker2 yet, so nothing was updated"},
		{name: "U none set up", key: "U", hosts: []model.HostMetrics{unset}, says: "No server is set up yet"},
		{name: "U current and not set up", key: "U", hosts: []model.HostMetrics{current, {Alias: "worker2", Link: model.LinkNotSetUp}}, says: "worker1 already runs v0.6.0; worker2 is not set up"},
		{name: "number", key: "1", hosts: []model.HostMetrics{older}},
	}
	for _, place := range []string{"settings", "onboarding"} {
		for _, tc := range cases {
			t.Run(place+" "+tc.name, func(t *testing.T) {
				f := newServerFixture(t, local, tc.hosts...)
				if place == "settings" {
					f.openSettingsServers(t)
				} else {
					f.openOnboardingServers()
				}
				sendKey(f.m, tc.key)
				target := "worker1"
				if tc.all {
					target = "--all"
				}
				var want [][]string
				if tc.verb != "" {
					want = [][]string{f.args(tc.verb, target)}
				}
				if !slices.EqualFunc(f.launcher.calls, want, slices.Equal) {
					t.Fatalf("started %v, want %v", f.launcher.calls, want)
				}
				if view := serverView(f.m); !strings.Contains(view, tc.says) {
					t.Fatalf("want %q:\n%s", tc.says, viewText(f.m))
				}
			})
		}
	}
}

func TestServerKeyHintsAndButtonMatchTheSelectedRow(t *testing.T) {
	f := newServerFixture(t, "v0.6.0", readyHost("worker1", "v0.5.0"), readyHost("worker2", "v0.6.0"), model.HostMetrics{Alias: "worker3", Link: model.LinkNotSetUp})
	f.openSettingsServers(t)
	check := func(row string, want, unwanted []string) {
		t.Helper()
		view := serverView(f.m)
		for _, w := range want {
			if !strings.Contains(view, w) {
				t.Errorf("%s: missing %q:\n%s", row, w, viewText(f.m))
			}
		}
		for _, w := range unwanted {
			if strings.Contains(view, w) {
				t.Errorf("%s: unexpected %q:\n%s", row, w, viewText(f.m))
			}
		}
	}
	check("older", []string{"u update", "update all ⇧U", "copy command y", "j/k move"}, []string{"s set up"})
	sendKey(f.m, "j")
	check("current", []string{"update all ⇧U", "copy command y"}, []string{"u update", "s set up"})
	sendKey(f.m, "j")
	check("not set up", []string{"s set up", "update all ⇧U", "copy command y"}, []string{"u update"})
	sendKey(f.m, "j")
	check("add row", []string{"update all ⇧U", "↵ add server"}, []string{"u update", "s set up", "copy command y"})
}

func TestServerCopyKeyCopiesTheMatchingCommand(t *testing.T) {
	f := newServerFixture(t, "v0.6.0", readyHost("worker1", "v0.6.0"), model.HostMetrics{Alias: "worker2", Link: model.LinkNotSetUp})
	f.openSettingsServers(t)
	sendKey(f.m, "y")
	sendKey(f.m, "j")
	sendKey(f.m, "y")
	if !slices.Equal(f.copied, []string{"dispatch server update worker1", "dispatch server setup worker2"}) {
		t.Fatalf("copied %v", f.copied)
	}
}

func TestServerActionShowsStepsAndReportsSuccess(t *testing.T) {
	f := newServerFixture(t, "v0.6.0", readyHost("worker1", "v0.5.0"))
	f.openSettingsServers(t)
	cmd := sendKey(f.m, "u")
	if view := serverView(f.m); !strings.Contains(view, "Updating worker1 to v0.6.0") || !strings.Contains(view, "esc cancel") || strings.Contains(view, "u update") {
		t.Fatalf("busy view:\n%s", viewText(f.m))
	}
	cmd = f.deliver(t, cmd, serverEvent{step: "Copying dispatch v0.6.0 to worker1..."})
	if view := serverView(f.m); !strings.Contains(view, "Copying dispatch v0.6.0 to worker1...") {
		t.Fatalf("step view:\n%s", viewText(f.m))
	}
	for _, key := range []string{"u", "U", "j", "enter"} {
		sendKey(f.m, key)
	}
	if len(f.launcher.calls) != 1 || f.m.settingsModal.workflow.serverCursor != 0 {
		t.Fatalf("keys were taken while busy: %v", f.launcher.calls)
	}
	f.m.hosts = []model.HostMetrics{readyHost("worker1", "v0.6.0")}
	refresh := f.deliver(t, cmd, serverEvent{done: true, stdout: []byte(`[{"alias":"worker1","updated":true,"version":"v0.6.0"}]`)})
	if view := serverView(f.m); !strings.Contains(view, "worker1 now runs v0.6.0") || strings.Contains(view, "Updating") {
		t.Fatalf("done view:\n%s", viewText(f.m))
	}
	if refresh == nil {
		t.Fatal("the snapshot was not refreshed")
	}
	if _, ok := refresh().(snapshotLoadedMsg); !ok {
		t.Fatal("the snapshot was not refreshed")
	}
}

func TestServerActionCancelWaitsForTheCommandToEnd(t *testing.T) {
	f := newServerFixture(t, "v0.6.0", readyHost("worker1", "v0.5.0"))
	f.openSettingsServers(t)
	cmd := sendKey(f.m, "u")
	sendKey(f.m, "esc")
	job := f.launcher.jobs[0]
	if job.interrupts != 1 {
		t.Fatalf("interrupts %d", job.interrupts)
	}
	if view := serverView(f.m); !strings.Contains(view, "Stopping...") {
		t.Fatalf("view:\n%s", viewText(f.m))
	}
	sendKey(f.m, "u")
	sendKey(f.m, "U")
	if len(f.launcher.calls) != 1 {
		t.Fatalf("a second action started while stopping: %v", f.launcher.calls)
	}
	if view := serverView(f.m); !strings.Contains(view, "Still stopping the last server action") || !strings.Contains(view, "Stopping...") {
		t.Fatalf("view:\n%s", viewText(f.m))
	}
	sendKey(f.m, "esc")
	if f.m.settingsModal.workflow.serversOpen || job.interrupts != 1 {
		t.Fatalf("a second esc should leave the view: open %v interrupts %d", f.m.settingsModal.workflow.serversOpen, job.interrupts)
	}
	sendKey(f.m, "esc")
	f.deliver(t, cmd, serverEvent{done: true, stdout: []byte(`[{"alias":"worker1","updated":false,"error":"interrupted; dispatch on worker1 was not changed"}]`)})
	if f.m.toastText != "Stopped updating worker1; worker1: interrupted; dispatch on worker1 was not changed" || f.m.toastErr {
		t.Fatalf("late result toast %q %v", f.m.toastText, f.m.toastErr)
	}
	f.openSettingsServers(t)
	sendKey(f.m, "u")
	if len(f.launcher.calls) != 2 {
		t.Fatalf("no new action after the old one ended: %v", f.launcher.calls)
	}
}

func TestCancellingUpdateAllNamesWhatWasNotUpdated(t *testing.T) {
	f := newServerFixture(t, "v0.6.0", readyHost("worker1", "v0.5.0"), readyHost("worker2", "v0.5.0"), model.HostMetrics{Alias: "worker3", Link: model.LinkNotSetUp})
	f.openSettingsServers(t)
	cmd := sendKey(f.m, "U")
	sendKey(f.m, "esc")
	f.deliver(t, cmd, serverEvent{done: true, killed: true, stdout: []byte(`[{"alias":"worker1","updated":true,"version":"v0.6.0"},{"alias":"worker2","updated":true,"version":"v0.6.0","error":"interrupted; dispatch v0.6.0 is installed and running on worker2, but the link was not checked"},{"alias":"worker4","updated":false,"error":"not updated: interrupted"}]`)})
	view := serverView(f.m)
	for _, want := range []string{"Stopped updating the servers", "was killed", "worker1 now runs v0.6.0", "worker2: interrupted; dispatch v0.6.0 is installed and running on worker2", "worker4: not updated: interrupted", "worker3 is not set up"} {
		if !strings.Contains(view, want) {
			t.Fatalf("want %q:\n%s", want, viewText(f.m))
		}
	}
}

func TestAServerTheDaemonHasNotLinkedYetIsNotTreatedAsNotSetUp(t *testing.T) {
	f := newServerFixture(t, "v0.6.0", readyHost("worker1", "v0.6.0"))
	f.m.hosts = []model.HostMetrics{{Alias: "worker1", Link: model.LinkNotSetUp}}
	f.openSettingsServers(t)
	if view := serverView(f.m); !strings.Contains(view, "worker1 state unknown") {
		t.Fatalf("view:\n%s", viewText(f.m))
	}
	sendKey(f.m, "s")
	sendKey(f.m, "U")
	if len(f.launcher.calls) != 0 {
		t.Fatalf("started %v", f.launcher.calls)
	}
}

func TestServerActionsAreSharedByOnboardingAndSettings(t *testing.T) {
	f := newServerFixture(t, "v0.6.0", readyHost("worker1", "v0.5.0"))
	f.openOnboardingServers()
	cmd := sendKey(f.m, "u")
	if view := serverView(f.m); !strings.Contains(view, "Updating worker1 to v0.6.0") || !strings.Contains(view, "esc cancel") {
		t.Fatalf("onboarding busy view:\n%s", viewText(f.m))
	}
	for _, key := range []string{"e", "q", "h", "l"} {
		sendKey(f.m, key)
	}
	if f.m.onboardingModal.step != onboardStepServers {
		t.Fatalf("left the step while busy: %v", f.m.onboardingModal.step)
	}
	sendKey(f.m, "esc")
	sendKey(f.m, "esc")
	if f.m.onboardingModal != nil {
		t.Fatal("a second esc should leave the dialog")
	}
	f.openSettingsServers(t)
	if view := serverView(f.m); !strings.Contains(view, "Stopping...") {
		t.Fatalf("settings does not show the running action:\n%s", viewText(f.m))
	}
	sendKey(f.m, "u")
	if len(f.launcher.calls) != 1 {
		t.Fatalf("two actions at once: %v", f.launcher.calls)
	}
	f.deliver(t, cmd, serverEvent{done: true, stdout: []byte(`[{"alias":"worker1","updated":true,"version":"v0.6.0"}]`)})
	if view := serverView(f.m); !strings.Contains(view, "worker1 now runs v0.6.0") || strings.Contains(view, "Stopped") {
		t.Fatalf("an action that finished anyway succeeded:\n%s", viewText(f.m))
	}
}

func TestServerActionFailuresAreShownInFull(t *testing.T) {
	long := "replace dispatch on worker2: mv: cannot move the staged binary over the installed one because the file system is read only"
	f := newServerFixture(t, "v0.6.0", readyHost("worker1", "v0.5.0"), readyHost("worker2", "v0.5.0"))
	f.openSettingsServers(t)
	cmd := sendKey(f.m, "U")
	if view := serverView(f.m); !strings.Contains(view, "Updating all servers to v0.6.0") {
		t.Fatalf("view:\n%s", viewText(f.m))
	}
	f.deliver(t, cmd, serverEvent{done: true, err: errors.New("exit status 1"), stdout: []byte(`[{"alias":"worker1","updated":true,"version":"v0.6.0"},{"alias":"worker2","updated":false,"error":"` + long + `"}]`)})
	view := serverView(f.m)
	for _, want := range []string{"worker1 now runs v0.6.0", "worker2: " + long} {
		if !strings.Contains(view, want) {
			t.Fatalf("want %q:\n%s", want, viewText(f.m))
		}
	}

	f = newServerFixture(t, "v0.6.0", model.HostMetrics{Alias: "worker1", Link: model.LinkNotSetUp})
	f.openSettingsServers(t)
	cmd = sendKey(f.m, "s")
	if view := serverView(f.m); !strings.Contains(view, "Setting up worker1") {
		t.Fatalf("view:\n%s", viewText(f.m))
	}
	f.deliver(t, cmd, serverEvent{done: true, stdout: []byte(`{"error":"cannot reach worker1 over rex: timed out","help":["Check that 'rex -S worker1 whoami' works","second hint"]}`)})
	view = serverView(f.m)
	for _, want := range []string{"cannot reach worker1 over rex: timed out", "Check that 'rex -S worker1 whoami' works"} {
		if !strings.Contains(view, want) {
			t.Fatalf("want %q:\n%s", want, viewText(f.m))
		}
	}
	if strings.Contains(view, "second hint") {
		t.Fatalf("only the first hint is shown:\n%s", view)
	}

	cmd = sendKey(f.m, "s")
	f.deliver(t, cmd, serverEvent{done: true, err: errors.New("exit status 2"), stderr: []byte("Connecting to worker1...\npanic: boom\n")})
	if view := serverView(f.m); !strings.Contains(view, "dispatch server setup failed: panic: boom") {
		t.Fatalf("view:\n%s", viewText(f.m))
	}

	f.launcher.err = errors.New("fork failed")
	sendKey(f.m, "s")
	if view := serverView(f.m); !strings.Contains(view, "Could not start dispatch server setup: fork failed") {
		t.Fatalf("view:\n%s", viewText(f.m))
	}
}

func TestServerResultTooLongForTheDialogCanBeScrolled(t *testing.T) {
	f := newServerFixture(t, "v0.6.0", readyHost("worker1", "v0.5.0"))
	f.m.width, f.m.height = 60, 14
	f.openSettingsServers(t)
	cmd := sendKey(f.m, "u")
	long := strings.Repeat("the staged binary was refused ", 12) + "final-word"
	f.deliver(t, cmd, serverEvent{done: true, stdout: []byte(`[{"alias":"worker1","updated":false,"error":"` + long + `"}]`)})
	seen := serverView(f.m)
	for range 20 {
		sendKey(f.m, "j")
		seen += serverView(f.m)
	}
	if !strings.Contains(seen, "worker1: the staged") || !strings.Contains(seen, "final-word") {
		t.Fatalf("the error is cut:\n%s", viewText(f.m))
	}
	sendKey(f.m, "esc")
	if view := serverView(f.m); !f.m.settingsModal.workflow.serversOpen || !strings.Contains(view, "worker1 v0.5.0") {
		t.Fatalf("esc should return to the list:\n%s", view)
	}
}

func TestServerSetupRereadsTheHostsItChanged(t *testing.T) {
	f := newServerFixture(t, "v0.6.0", model.HostMetrics{Alias: "worker1", Link: model.LinkNotSetUp})
	f.openSettingsServers(t)
	cmd := sendKey(f.m, "s")
	child, err := config.Load(f.m.cfg.BaseDir)
	if err != nil {
		t.Fatal(err)
	}
	child.Hosts[0].Server, child.Hosts[0].Socket = true, "/run/dispatch.sock"
	if err := child.Save(); err != nil {
		t.Fatal(err)
	}
	f.deliver(t, cmd, serverEvent{done: true, stdout: []byte(`{"server":{"alias":"worker1","version":"v0.6.0"},"warnings":["run d-1 was not handed over: busy"]}`)})
	if !f.m.cfg.Hosts[0].Server || f.m.cfg.Hosts[0].Socket != "/run/dispatch.sock" {
		t.Fatalf("stale hosts in memory: %+v", f.m.cfg.Hosts)
	}
	if hc, ok := f.m.hostsMgr.Find("worker1"); !ok || !hc.Server {
		t.Fatalf("stale hosts in the host manager: %+v", hc)
	}
	view := serverView(f.m)
	for _, want := range []string{"worker1 now runs v0.6.0", "run d-1 was not handed over: busy"} {
		if !strings.Contains(view, want) {
			t.Fatalf("want %q:\n%s", want, viewText(f.m))
		}
	}
}

func TestServersViewFitsEveryTerminalSize(t *testing.T) {
	longAlias := "build-machine-in-the-back-office"
	hosts := []model.HostMetrics{
		readyHost(longAlias, "v0.6.0-148-ge3fcfd8-dirty"),
		linkedHost("worker2", "needs-update", "v0.5.0"),
	}
	for _, size := range [][2]int{{120, 34}, {80, 24}, {60, 14}} {
		for _, place := range []string{"settings", "onboarding"} {
			f := newServerFixture(t, "v0.6.0", hosts...)
			f.m.width, f.m.height = size[0], size[1]
			if place == "settings" {
				f.openSettingsServers(t)
			} else {
				f.openOnboardingServers()
			}
			f.m.hosts[1].LinkDetail = strings.Repeat("a very long link detail ", 10)
			rowLine := func() int {
				lines := strings.Split(viewText(f.m), "\n")
				return slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "worker2 ") })
			}
			fits := func(stage string) {
				t.Helper()
				view := viewText(f.m)
				lines := strings.Split(view, "\n")
				if len(lines) > size[1] {
					t.Errorf("%s %v %s: %d lines", place, size, stage, len(lines))
				}
				for _, line := range lines {
					if lipgloss.Width(line) > size[0] {
						t.Errorf("%s %v %s: wide line %q", place, size, stage, line)
					}
				}
				for _, want := range []string{"ready (0/3)", "needs update", "build-", "…"} {
					if !strings.Contains(view, want) {
						t.Errorf("%s %v %s: missing %q:\n%s", place, size, stage, want, view)
					}
				}
			}
			fits("idle")
			sendKey(f.m, "j")
			before := rowLine()
			cmd := sendKey(f.m, "u")
			fits("busy")
			cmd = f.deliver(t, cmd, serverEvent{step: "Copying dispatch v0.6.0 to worker2..."})
			fits("step")
			if got := rowLine(); got != before {
				t.Errorf("%s %v: the status moved the list from line %d to %d:\n%s", place, size, before, got, viewText(f.m))
			}
			f.deliver(t, cmd, serverEvent{done: true, stdout: []byte(`[{"alias":"worker2","updated":true,"version":"v0.6.0"}]`)})
			fits("done")
			if got := rowLine(); got != before {
				t.Errorf("%s %v: the result moved the list from line %d to %d:\n%s", place, size, before, got, viewText(f.m))
			}
		}
	}
}
