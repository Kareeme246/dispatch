package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func suspendedRun(t *testing.T, m *sandboxedMachine) {
	t.Helper()
	m.start()
	m.queue("run-1", nil)
	m.waitFor("run-1", model.RunWorking)
	if _, err := m.d.SuspendRun(context.Background(), "run-1"); err != nil {
		t.Fatal(err)
	}
}

func TestAShellHoldsOffResumeCloseAndPrune(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	suspendedRun(t, m)
	m.boxes.with(func() { m.boxes.state.boxes[m.run("run-1").Sandbox.Name].dirty = 1 })
	ctx, client := context.Background(), ipc.NewClient(m.cfg.SocketPath())
	session, err := client.OpenShell(ctx, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if session.Argv[0] != fakeTerminal || !m.boxes.one(t).running || m.run("run-1").Sandbox.LastCheck != nil {
		t.Fatalf("argv %q, box %+v", session.Argv, m.boxes.one(t))
	}
	for name, try := range map[string]func() error{
		"resume": func() error { _, err := client.ResumeRun(ctx, "run-1"); return err },
		"close":  func() error { _, err := client.CloseRun(ctx, "run-1", true); return err },
		"shell":  func() error { _, err := client.OpenShell(ctx, "run-1"); return err },
		"prune": func() error {
			res, err := client.Prune(ctx, ipc.PruneParams{All: true, IncludeParked: true, Force: true, Apply: true, SkipPools: true, SkipLogs: true})
			if err == nil && len(res.Runs) == 0 {
				err = errors.New(strings.Join(res.Warnings, " ") + fmt.Sprint(res.Skipped))
			}
			return err
		},
	} {
		if err := try(); err == nil || !strings.Contains(err.Error(), "open in a shell") {
			t.Errorf("%s during a shell: %v", name, err)
		}
	}
	m.d.TriggerPoll()
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	run := m.run("run-1")
	if m.boxes.one(t).running || run.Sandbox.Running || run.Sandbox.LastCheck == nil || !run.Sandbox.LastCheck.Dirty {
		t.Fatalf("after the shell: %+v", run.Sandbox)
	}
	if run, err = client.ResumeRun(ctx, "run-1"); err != nil || run.Status != model.RunWorking {
		t.Fatalf("resume after the shell: %s, %v", run.Status, err)
	}
	if _, err := client.OpenShell(ctx, "run-1"); err == nil || !strings.Contains(err.Error(), "dispatch run suspend run-1") {
		t.Fatalf("a shell beside the agent: %v", err)
	}
}

func TestADroppedShellStopsTheSandbox(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	suspendedRun(t, m)
	session, err := ipc.NewClient(m.cfg.SocketPath()).OpenShell(context.Background(), "run-1")
	if err != nil {
		t.Fatal(err)
	}
	m.boxes.with(func() { m.boxes.failOnce["stop"] = errors.New("gateway busy") })
	if err := session.Close(); err == nil || !strings.Contains(err.Error(), "gateway busy") {
		t.Fatalf("the failed stop was not reported: %v", err)
	}
	m.idleSandbox("run-1")
	if m.boxes.one(t).running {
		t.Fatal("the sandbox still runs")
	}
}

func TestTheReportAndTheTestUseTheMachinesOwnTools(t *testing.T) {
	m := newSandboxedMachine(t, func(c *config.Config) { c.Sandbox.Provider = model.SandboxOpenShell })
	m.start()
	client, ctx := ipc.NewClient(m.cfg.SocketPath()), context.Background()
	report, err := client.CheckSandbox(ctx, ipc.SandboxParams{})
	if err != nil || !report.Ready || !slices.ContainsFunc(report.Checks, func(c ipc.SandboxCheck) bool { return c.Harness == "claude" && c.OK }) {
		t.Fatalf("report %+v, %v", report, err)
	}
	if _, err := m.st.UpsertProject(model.Project{Name: "app", LocalPath: "/repo/app", Owner: "acme", Repo: "app", GitHost: "github.com"}); err != nil {
		t.Fatal(err)
	}
	test, err := client.TestSandbox(ctx, ipc.SandboxParams{Harness: "claude"})
	if err == nil || !strings.Contains(err.Error(), "answered nothing") || len(m.boxes.state.boxes) != 0 {
		t.Fatalf("a silent agent: %+v, %v, left %d", test, err, len(m.boxes.state.boxes))
	}
	m.boxes.with(func() { m.boxes.answer = "\x1b[1mready\x1b[0m\n" })
	if test, err = client.TestSandbox(ctx, ipc.SandboxParams{Harness: "claude"}); err != nil || test.Answer != "ready" || test.Repo != "acme/app" {
		t.Fatalf("test %+v, %v", test, err)
	}
	m.boxes.with(func() { m.boxes.problem = "openshell is not installed" })
	if report, err = client.CheckSandbox(ctx, ipc.SandboxParams{}); err != nil || report.Ready || !strings.Contains(report.Problem(), "local: openshell is not installed; run 'fix it'") {
		t.Fatalf("report %+v, %v", report, err)
	}
	if len(m.boxes.state.boxes) != 0 || m.hostLaunches() != 0 {
		t.Fatal("the test left something behind")
	}
}
