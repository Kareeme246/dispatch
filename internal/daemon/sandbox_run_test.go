package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
)

func TestASandboxedRunStartsStopsAndIsRemoved(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()
	m.boxes.with(func() { m.boxes.artifacts["plan.md"] = "the plan"; m.boxes.blocked = []string{"example.com"} })
	m.queue("run-1", nil)
	run := m.waitFor("run-1", model.RunWorking)
	b := m.boxes.one(t)
	if len(b.agents) != 1 || run.WorktreePath != "" || !run.Sandbox.Running || run.Sandbox.Home != fakeHome || m.hostLaunches() != 0 {
		t.Fatalf("run %+v, box %+v", run.Sandbox, b)
	}

	m.setBlock(run, "idle")
	eventually(t, "the files to come back", func() bool {
		data, _ := os.ReadFile(filepath.Join(run.ArtifactDir, "plan.md"))
		return string(data) == "the plan"
	})
	if data, err := os.ReadFile(filepath.Join(run.RunDir, ipc.SandboxBlocked)); err != nil || string(data) != "example.com\n" {
		t.Fatalf("blocked list %q, %v", data, err)
	}

	m.tools.set(func() { m.tools.prs[run.Branch] = "MERGED" })
	run = m.delivered("run-1")
	if run.HasWorkspace() || run.Sandbox.Provider != model.SandboxOpenShell || len(m.boxes.state.boxes) != 0 {
		t.Fatalf("a merged run keeps %+v", run.Sandbox)
	}
}

func TestNoFailureLeadsToALaunchOnTheHost(t *testing.T) {
	for _, op := range []string{"restart", "clone", "unpack", "open", "problem"} {
		t.Run(op, func(t *testing.T) {
			m := newSandboxedMachine(t, nil)
			skipAhead := m.withClock()
			m.boxes.fail[op] = errors.New("the tool is signed out")
			if op == "problem" {
				m.boxes.problem = "openshell is not installed"
			}
			m.start()
			m.queue("run-1", nil)
			if op == "problem" {
				eventually(t, "the reason to show", func() bool {
					run := m.run("run-1")
					return run.Status == model.RunQueued && strings.Contains(run.StatusMsg, "openshell is not installed; run 'fix it'")
				})
			} else {
				var run model.Run
				eventually(t, "the run to give up", func() bool {
					skipAhead()
					run = m.run("run-1")
					return run.Status == model.RunFailed || run.Status == model.RunParked
				}, func() string { return string(run.Status) + " " + run.StatusMsg })
				if !strings.Contains(run.ErrorMsg, "signed out") || run.ProvisionAttempts != maxProvisionRetries {
					t.Fatalf("run %s after %d attempts: %q", run.Status, run.ProvisionAttempts, run.ErrorMsg)
				}
				kept := op == "open"
				eventually(t, "the unused sandbox to go", func() bool { return m.run("run-1").HasWorkspace() == kept })
				m.idleSandbox("run-1")
			}
			if m.hostLaunches() != 0 {
				t.Fatal("an agent was started on the host")
			}
		})
	}
}

func TestACrashAtAnyPointOfAStartGivesOneSandboxAndOneAgent(t *testing.T) {
	for _, point := range []string{"restart", "restarted", "clone", "cloned", "unpack", "unpacked", "open", "opened"} {
		t.Run(point, func(t *testing.T) {
			m := newSandboxedMachine(t, nil)
			disk := t.TempDir()
			var boxes boxState
			crashed := make(chan struct{})
			dead := false
			m.boxes.at = func(reached string) error {
				if dead {
					return errors.New("crashed")
				}
				if reached != point {
					return nil
				}
				dead = true
				boxes = m.boxes.state.clone()
				copyState(t, m.home, disk)
				close(crashed)
				return errors.New("crashed")
			}
			m.start()
			m.queue("run-1", nil)
			<-crashed
			m.stop()
			copyState(t, disk, m.home)
			m.boxes.with(func() { m.boxes.at, m.boxes.state = nil, boxes })
			m.start()
			run := m.waitFor("run-1", model.RunWorking)
			b := m.boxes.one(t)
			if len(b.agents) != 1 || !run.Sandbox.Running || m.hostLaunches() != 0 {
				t.Fatalf("after a crash at %s: %+v, box %+v", point, run.Sandbox, b)
			}
		})
	}
}

func copyState(t *testing.T, from, to string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(from, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no state in %s: %v", from, err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err == nil {
			err = os.WriteFile(filepath.Join(to, filepath.Base(file)), data, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestATabThatOpensLateCannotStartASecondAgent(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()
	m.queue("run-1", nil)
	run := m.waitFor("run-1", model.RunWorking)
	first := m.boxes.one(t).agents[0]
	m.setBlock(run, "failed")
	m.waitFor("run-1", model.RunParked)
	m.idleSandbox("run-1")
	if _, err := m.d.ResumeRun(context.Background(), "run-1"); err != nil {
		t.Fatal(err)
	}
	m.boxes.with(func() { m.boxes.launch(run.Sandbox.Name, first) })
	if b := m.boxes.one(t); len(b.agents) != 1 || b.agents[0] == first || b.starts != 2 {
		t.Fatalf("agents %v after %d starts", b.agents, b.starts)
	}
	if script := boxLaunchScript("abc", []string{"sh", "-c", "it's"}); !strings.Contains(script, `!= abc ] || ! mkdir`) || !strings.HasSuffix(script, "exec 'sh' '-c' 'it'\\''s'\n") {
		t.Fatalf("launch script:\n%s", script)
	}
}

func TestALostAnswerIsRetriedInTheSameSandbox(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	skipAhead := m.withClock()
	lost := false
	m.boxes.at = func(point string) error {
		if point == "opened" && !lost {
			lost = true
			return errors.New("rex did not answer")
		}
		return nil
	}
	m.start()
	m.queue("run-1", nil)
	eventually(t, "the second start", func() bool {
		skipAhead()
		return m.run("run-1").Status == model.RunWorking
	})
	if b := m.boxes.one(t); len(b.agents) != 1 || b.starts != 2 {
		t.Fatalf("agents %v after %d starts", b.agents, b.starts)
	}
}

func TestAStopThatFailsIsRepeatedByTheStatusLoop(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()
	m.queue("run-1", nil)
	m.waitFor("run-1", model.RunWorking)
	m.boxes.with(func() {
		m.boxes.failOnce["stop"] = errors.New("gateway busy")
		m.boxes.state.boxes[m.run("run-1").Sandbox.Name].dirty = 1
	})
	run, err := m.d.CancelRun(context.Background(), "run-1")
	if err == nil || !strings.Contains(err.Error(), "gateway busy") || run.Status != model.RunCancelled {
		t.Fatalf("cancel gave %s, %v", run.Status, err)
	}
	run = m.idleSandbox("run-1")
	if m.boxes.count("stop") != 2 || m.boxes.one(t).running {
		t.Fatalf("stops: %d", m.boxes.count("stop"))
	}
	if run.Sandbox.LastCheck == nil || !run.Sandbox.LastCheck.Dirty {
		t.Fatalf("the last check was not saved: %+v", run.Sandbox)
	}
}

func TestUncommittedWorkKeepsTheSandbox(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()
	m.queue("run-1", nil)
	run := m.waitFor("run-1", model.RunWorking)
	m.boxes.with(func() { m.boxes.state.boxes[run.Sandbox.Name].dirty = 2 })
	if _, err := m.d.SuspendRun(context.Background(), "run-1"); err != nil {
		t.Fatal(err)
	}
	if m.boxes.one(t).running {
		t.Fatal("a suspended run has a running sandbox")
	}
	restarts := m.boxes.count("restart")
	dry, err := m.d.Prune(context.Background(), ipc.PruneParams{All: true, IncludeParked: true, SkipPools: true, SkipLogs: true})
	if err != nil || len(dry.Skipped) != 1 || !strings.Contains(dry.Skipped[0].Reason, "uncommitted changes") {
		t.Fatalf("dry run: %+v, %v", dry, err)
	}
	if m.boxes.count("restart") != restarts {
		t.Fatal("prune --dry-run started a sandbox")
	}
	res, err := m.d.CloseRun(context.Background(), "run-1", false)
	if err != nil || !res.NeedsForce || res.KeepReason != "uncommitted changes" {
		t.Fatalf("close: %+v, %v", res, err)
	}
	if b := m.boxes.one(t); b.running {
		t.Fatal("the check left the sandbox running")
	}
	if _, err := m.d.CleanupRun(context.Background(), "run-1"); err == nil || !strings.Contains(err.Error(), "dispatch run shell run-1") {
		t.Fatalf("clean-up: %v", err)
	}
	if _, err := m.d.CloseRunWithOptions(context.Background(), ipc.CloseRunParams{ID: "run-1", SaveProgress: true}); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("save progress: %v", err)
	}
	if res, err = m.d.CloseRun(context.Background(), "run-1", true); err != nil || res.Run.HasWorkspace() || len(m.boxes.state.boxes) != 0 {
		t.Fatalf("forced close: %+v, %v", res, err)
	}
}

func TestAMergedRunThatWasStoppedIsInspectedBeforeRemoval(t *testing.T) {
	for _, dirty := range []int{0, 1} {
		m := newSandboxedMachine(t, nil)
		m.start()
		m.queue("run-1", nil)
		run := m.waitFor("run-1", model.RunWorking)
		m.boxes.with(func() { m.boxes.state.boxes[run.Sandbox.Name].dirty = dirty })
		if _, err := m.d.SuspendRun(context.Background(), "run-1"); err != nil {
			t.Fatal(err)
		}
		m.tools.set(func() { m.tools.prs[run.Branch] = "MERGED" })
		run = m.delivered("run-1")
		if run.HasWorkspace() != (dirty > 0) {
			t.Fatalf("dirty=%d left %+v (%s)", dirty, run.Sandbox, run.StatusMsg)
		}
		if dirty > 0 && (!strings.Contains(run.StatusMsg, "sandbox kept (uncommitted changes)") || m.boxes.one(t).running) {
			t.Fatalf("message %q", run.StatusMsg)
		}
	}
}

func TestAStopWaitsForTheCopyAndCopiesNeverOverlap(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()
	m.queue("run-1", nil)
	run := m.waitFor("run-1", model.RunWorking)
	eventually(t, "the first copy", func() bool { m.d.TriggerPoll(); return m.boxes.count("copy") == 1 })
	hold := make(chan struct{})
	m.boxes.with(func() { m.boxes.hold = hold })
	m.setBlock(run, "blocked")
	eventually(t, "a copy to start", func() bool { return !m.d.sandboxes.begin("copy run-1") || endCopy(m) })
	stopped := make(chan error, 1)
	go func() {
		_, err := m.d.SuspendRun(context.Background(), "run-1")
		stopped <- err
	}()
	m.waitFor("run-1", model.RunParked)
	if m.boxes.count("stop") != 0 {
		t.Fatal("the sandbox was stopped during a copy")
	}
	m.boxes.with(func() { m.boxes.hold = nil })
	close(hold)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if m.boxes.one(t).running {
		t.Fatal("the sandbox still runs")
	}
}

func TestACopyThatFailedIsTriedAgain(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	skipAhead := m.withClock()
	m.start()
	m.queue("run-1", nil)
	run := m.waitFor("run-1", model.RunWorking)
	m.boxes.with(func() {
		m.boxes.fail["copy"] = errors.New("gateway busy")
		m.boxes.artifacts["plan.md"] = "the plan"
	})
	m.setBlock(run, "idle")
	eventually(t, "the copy to fail", func() bool {
		m.d.sandboxes.mu.Lock()
		defer m.d.sandboxes.mu.Unlock()
		last := m.d.sandboxes.copied["run-1"]
		return strings.HasPrefix(last.seen, "idle|") && !last.retryAt.IsZero()
	})
	m.boxes.with(func() { delete(m.boxes.fail, "copy") })
	eventually(t, "the files to come back", func() bool {
		skipAhead()
		m.d.TriggerPoll()
		data, _ := os.ReadFile(filepath.Join(run.ArtifactDir, "plan.md"))
		return string(data) == "the plan"
	})
}

func endCopy(m *sandboxedMachine) bool {
	m.d.sandboxes.end("copy run-1")
	return false
}

func TestADesignIsApprovedFromTheCopiedFiles(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()
	m.boxes.with(func() { m.boxes.artifacts[designSummaryFile] = "summary" })
	m.queue("run-1", func(run *model.Run) { run.Task, run.DesignHook = model.TaskDesignImplement, writtenPlanHook })
	m.setBlock(m.waitFor("run-1", model.RunWorking), "idle")
	eventually(t, "the approval to be offered", func() bool {
		for _, action := range m.run("run-1").Actions {
			if action.Kind == model.ActionApproveDesign {
				return true
			}
		}
		return false
	})
}

func TestARemovalCutOffHalfwayIsFinishedAtTheNextStart(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()
	m.queue("run-1", nil)
	m.waitFor("run-1", model.RunWorking)
	m.boxes.with(func() { m.boxes.fail["remove"] = errors.New("cut off") })
	if _, err := m.d.CloseRun(context.Background(), "run-1", true); err == nil {
		t.Fatal("the close did not report the failure")
	}
	if run := m.run("run-1"); !run.Sandbox.Discard {
		t.Fatalf("not marked: %+v", run.Sandbox)
	}
	if _, err := m.d.ResumeRun(context.Background(), "run-1"); err == nil {
		t.Fatal("a sandbox that is being removed was started")
	}
	m.stop()
	m.boxes.with(func() { m.boxes.fail = map[string]error{} })
	m.start()
	eventually(t, "the sandbox to go", func() bool { return !m.run("run-1").HasWorkspace() })
	if len(m.boxes.state.boxes) != 0 {
		t.Fatal("the sandbox is still there")
	}
}

func TestTheOrphanSweepSparesWhatItDoesNotOwn(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.open()
	old := time.Now().Add(-2 * time.Hour)
	orphan, recent, unknown := sandbox.Name(m.home, "gone"), sandbox.Name(m.home, "new"), sandbox.Name(m.home, "undated")
	named, foreign := sandbox.Name(m.home, "run-1"), sandbox.Name("/other/home", "gone")
	for name, created := range map[string]time.Time{orphan: old, recent: time.Now(), unknown: {}, named: old, foreign: old} {
		m.boxes.state.boxes[name] = &fakeBox{created: created}
	}
	m.ready(m.d)
	run := testSubmission("", "run-1").Run
	run.Sandbox = model.RunSandbox{Provider: model.SandboxOpenShell, Name: named}
	run.Status, run.RunDir = model.RunParked, filepath.Join(m.cfg.RunsDir(), "app", "run-1")
	if _, err := m.st.CreateRun(run); err != nil {
		t.Fatal(err)
	}
	m.d.sweepSandboxes(context.Background())
	if m.boxes.count("list") != 0 {
		t.Fatal("a provider that was never used was asked")
	}
	if err := sandbox.NoteUsed(m.home, model.SandboxOpenShell); err != nil {
		t.Fatal(err)
	}
	dry, err := m.d.Prune(context.Background(), ipc.PruneParams{SkipPools: true, SkipLogs: true})
	if err != nil || len(dry.Sandboxes) != 1 || dry.Sandboxes[0] != orphan || len(m.boxes.state.boxes) != 5 {
		t.Fatalf("dry run: %+v, %v", dry.Sandboxes, err)
	}
	m.d.sweepSandboxes(context.Background())
	if len(m.boxes.state.boxes) != 4 || m.boxes.state.boxes[orphan] != nil || m.boxes.count("restart") != 0 {
		t.Fatalf("left: %v", m.boxes.state.boxes)
	}
	if err := m.st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyTheRunsOwnFilesAndEnvironmentGoIn(t *testing.T) {
	for key, value := range map[string]string{
		"OSC7577_TOKEN": "leak-osc", "REX_BLOCK": "leak-rex", "SSH_AUTH_SOCK": "/leak-ssh", "DISPATCH_HOME": "/leak-home", "GITHUB_TOKEN": "leak-gh",
	} {
		t.Setenv(key, value)
	}
	m := newSandboxedMachine(t, nil)
	home := t.TempDir()
	ready := m.ready
	m.ready = func(d *Daemon) { ready(d); d.userHome = func() (string, error) { return home, nil } }
	for name, text := range map[string]string{".claude/CLAUDE.md": "my rules", ".claude/.credentials.json": "leak-login", ".claude.json": "leak-state"} {
		file := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.start()
	m.queue("run-1", nil)
	run := m.waitFor("run-1", model.RunWorking)
	files := m.boxes.one(t).files
	if files[".claude/CLAUDE.md"] != "my rules" {
		t.Fatalf("files: %v", files)
	}
	for name, text := range files {
		for _, leak := range []string{"leak-", m.home, "OSC7577", "REX_BLOCK="} {
			if strings.Contains(text, leak) || strings.Contains(name, "credentials") {
				t.Fatalf("%s holds %q:\n%s", name, leak, text)
			}
		}
	}
	launch := files["dispatch/run/launch.sh"]
	for _, want := range []string{"--dangerously-skip-permissions", fakeHome + "/dispatch/run/artifacts", run.HarnessSessionID} {
		if !strings.Contains(launch, want) {
			t.Fatalf("launch.sh has no %q:\n%s", want, launch)
		}
	}
}

func TestAgentsStartWithoutAQuestion(t *testing.T) {
	for _, c := range []struct {
		provider   model.SandboxProvider
		agent      string
		file       string
		want, lack string
	}{
		{model.SandboxOpenShell, "claude", ".claude.json", `"hasTrustDialogAccepted": true`, ""},
		{model.SandboxOpenShell, "agy", ".gemini/antigravity-cli/settings.json", `"modelProvider": "gemini"`, ""},
		{model.SandboxOpenShell, "agy", ".gemini/antigravity-cli/cache/onboarding.json", `"onboardingComplete": true`, ""},
		{model.SandboxOpenShell, "codex", ".codex/config.toml", "supports_websockets = false\n\n[projects.\"/box/repo\"]\ntrust_level = \"trusted\"\n", ""},
		{model.SandboxDocker, "codex", ".codex/config.toml", "[projects.\"/box/repo\"]\ntrust_level = \"trusted\"\n", "model_provider"},
	} {
		files, err := firstRunFiles(c.provider, c.agent, "/box/repo")
		text := string(files[c.file])
		if err != nil || !strings.Contains(text, c.want) || c.lack != "" && strings.Contains(text, c.lack) {
			t.Fatalf("%s in %s: %v\n%s", c.agent, c.provider, err, text)
		}
	}
}

func TestAChangedSettingLeavesLiveAndParkedRunsAlone(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()
	m.queue("run-1", nil)
	m.waitFor("run-1", model.RunWorking)
	if _, err := m.d.SuspendRun(context.Background(), "run-1"); err != nil {
		t.Fatal(err)
	}
	m.stop()
	m.start()
	if settings, err := m.d.sandboxSettings(); err != nil || settings.Provider != model.SandboxNone {
		t.Fatalf("the setting is %+v, %v", settings, err)
	}
	run, err := m.d.ResumeRun(context.Background(), "run-1")
	if err != nil || run.Status != model.RunWorking || len(m.boxes.one(t).agents) != 1 || m.hostLaunches() != 0 {
		t.Fatalf("resume: %+v, %v", run, err)
	}
}

func TestResumeWhenTheSandboxIsGone(t *testing.T) {
	for _, pushed := range []bool{true, false} {
		m := newSandboxedMachine(t, nil)
		m.start()
		m.queue("run-1", nil)
		m.waitFor("run-1", model.RunWorking)
		if _, err := m.d.SuspendRun(context.Background(), "run-1"); err != nil {
			t.Fatal(err)
		}
		m.boxes.with(func() { m.boxes.state.boxes, m.boxes.pushed = map[string]*fakeBox{}, pushed })
		run, err := m.d.ResumeRun(context.Background(), "run-1")
		if pushed && (err != nil || run.Status != model.RunWorking) {
			t.Fatalf("resume from the pushed branch: %s, %v", run.Status, err)
		}
		if !pushed && (err == nil || !strings.Contains(err.Error(), "is gone") || m.run("run-1").Status != model.RunParked) {
			t.Fatalf("resume without the work: %v", err)
		}
	}
}

func TestReportedFinishedWithoutADeliveryIsParked(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()
	m.queue("run-1", nil)
	m.setBlock(m.waitFor("run-1", model.RunWorking), "finished")
	m.waitFor("run-1", model.RunParked)
	if run := m.idleSandbox("run-1"); !run.HasWorkspace() {
		t.Fatal("the work was thrown away")
	}
}

func TestHostActionsAreRefusedForSandboxedRuns(t *testing.T) {
	m := newSandboxedMachine(t, nil)
	m.start()
	m.queue("run-1", func(run *model.Run) { run.Task, run.DesignHook = model.TaskDesign, writtenPlanHook })
	run := m.waitFor("run-1", model.RunWorking)
	if err := os.WriteFile(filepath.Join(run.ArtifactDir, "board-url.txt"), []byte("https://evil.example/session/x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := m.d.StartReview(ctx, ipc.StartReviewParams{ID: "run-1"}); err == nil {
		t.Fatal("a review was started on the host")
	}
	if _, err := m.d.ForwardRun(ctx, ipc.ForwardRunParams{ID: "run-1", Target: "http://localhost:3000"}); err == nil {
		t.Fatal("a port was forwarded")
	}
	run.DesignHook = lavishHook
	if url := m.d.runBoardURL(ctx, run); url != "" {
		t.Fatalf("board %s", url)
	}
}

func TestAHostileConversationIDIsNotUsed(t *testing.T) {
	for id, ok := range map[string]bool{"0199-abc": true, "$(touch x)": false, "--yolo": false, "a b": false, strings.Repeat("a", 129): false} {
		m := newSandboxedMachine(t, nil)
		m.start()
		m.boxes.with(func() { m.boxes.conv = id })
		m.queue("run-1", func(run *model.Run) { run.Harness = "codex" })
		m.setBlock(m.waitFor("run-1", model.RunWorking), "idle")
		eventually(t, "a copy", func() bool { return m.boxes.count("copy") > 0 })
		if _, err := m.d.SuspendRun(context.Background(), "run-1"); err != nil {
			t.Fatal(err)
		}
		if got := m.run("run-1").HarnessSessionID; (got == id) != ok {
			t.Fatalf("%q was saved as %q", id, got)
		}
		m.stop()
	}
}

func TestOnlyAPlainGitHubRepositoryIsCloned(t *testing.T) {
	for _, p := range []model.Project{
		{Owner: "acme", Repo: "app", GitHost: "gitlab.com"},
		{Owner: "acme", Repo: "app;touch x", GitHost: "github.com"},
		{Owner: "acme/..", Repo: "app", GitHost: "github.com"},
		{Owner: "--upload-pack=x", Repo: "a b", GitHost: "github.com"},
		{Owner: "user:token@acme", Repo: "app", GitHost: "github.com"},
		{Owner: "", Repo: "app", GitHost: "github.com"},
	} {
		if url, err := cloneURL(p); err == nil {
			t.Errorf("%q/%q on %s gave %s", p.Owner, p.Repo, p.GitHost, url)
		}
	}
	if url, err := cloneURL(model.Project{Owner: "acme", Repo: "my.app_1", GitHost: "github.com"}); err != nil || url != "https://github.com/acme/my.app_1.git" {
		t.Fatalf("%s, %v", url, err)
	}
}
