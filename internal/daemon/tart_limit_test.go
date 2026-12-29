package daemon

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/link"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
	"github.com/Kareeme246/dispatch/internal/store"
)

func TestTartPerProjectOverrideAndFailClosed(t *testing.T) {
	_, st, _, d := setupTestEnv(t, nil)
	global := model.SandboxDocker
	d.sandboxSettings = func() (config.SandboxConfig, error) {
		return config.SandboxConfig{Provider: global}, nil
	}
	for _, p := range []model.Project{
		{Name: "ios-app", Owner: "acme", Repo: "ios-app", GitHost: "github.com", SandboxProvider: model.SandboxTart},
		{Name: "no-box", Owner: "acme", Repo: "no-box", GitHost: "github.com", SandboxProvider: model.SandboxNone},
	} {
		if _, err := st.UpsertProject(p); err != nil {
			t.Fatal(err)
		}
	}

	run, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "ios-app", Source: "github", IssueID: "1", Harness: "claude"})
	if err != nil {
		t.Fatalf("expected tart override to succeed: %v", err)
	}
	if run.Sandbox.Provider != model.SandboxTart {
		t.Fatalf("provider = %q, want tart", run.Sandbox.Provider)
	}

	if _, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "no-box", Source: "github", IssueID: "2", Harness: "claude"}); err == nil || !strings.Contains(err.Error(), "cannot disable sandboxing") {
		t.Fatalf("expected fail-closed refusal on downgrade to none, got %v", err)
	}

	global = model.SandboxNone
	run2, err := d.DispatchRun(context.Background(), model.DispatchRequest{Project: "ios-app", Source: "github", IssueID: "3", Harness: "claude"})
	if err != nil || run2.Sandbox.Provider != model.SandboxTart {
		t.Fatalf("project tart override with global none got %+v, err=%v", run2.Sandbox, err)
	}
}

func TestTartPerHostVMLimitsLocalOneAndServerTwo(t *testing.T) {
	cfg, _, _, d := setupTestEnv(t, nil)
	cfg.Scheduler.MaxConcurrentPerHost = 4
	cfg.Hosts = []config.HostConfig{{Alias: "pro16", RexHost: "pro16", Server: true}}
	d.sandboxSettings = func() (config.SandboxConfig, error) {
		return config.SandboxConfig{Provider: model.SandboxTart}, nil
	}
	boxes := newFakeSandboxes()
	d.sandboxes.open = func(model.SandboxProvider) (sandbox.Provider, error) {
		return boxes, nil
	}

	snap := &model.ResourceSnapshot{
		Local: &model.HostMetrics{Host: "local", Alias: "local", IsLocal: true, Verdict: "free"},
		Hosts: []model.HostMetrics{
			{Host: "pro16", Alias: "pro16", Verdict: "free"},
		},
	}
	servers := map[string]link.Status{
		"pro16": {
			Alias: "pro16",
			State: link.Ready,
			Server: ipc.ServerState{
				MaxRuns: 4,
				Sandboxes: []model.SandboxStatus{
					{Provider: model.SandboxTart, MaxActive: 2, Harnesses: []model.SandboxHarness{{Name: "claude"}}},
				},
			},
		},
	}

	queuedRun := model.Run{
		ID:            "run-q",
		Harness:       "claude",
		RequestedHost: "auto",
		Sandbox:       model.RunSandbox{Provider: model.SandboxTart},
	}

	activeCounts := map[string]int{"local": 1, "pro16": 0}
	tartCounts := map[string]int{"local": 1, "pro16": 0}
	host, _, ok := d.placeRun(context.Background(), snap, queuedRun, activeCounts, tartCounts, cfg, servers)
	if !ok || host != "pro16" {
		t.Fatalf("with local at 1/1 tart VM, expected overflow to pro16, got host=%q ok=%v", host, ok)
	}

	activeCounts["pro16"] = 2
	tartCounts["pro16"] = 2
	host, reason, ok := d.placeRun(context.Background(), snap, queuedRun, activeCounts, tartCounts, cfg, servers)
	if ok || !strings.Contains(reason, "tart macOS VM limit reached") {
		t.Fatalf("with local 1/1 and pro16 2/2, expected queue wait, got host=%q ok=%v reason=%q", host, ok, reason)
	}
}

func TestServerScheduleSlotsEnforcesTartLimit(t *testing.T) {
	m := newSandboxedMachine(t, func(c *config.Config) {
		c.Role = config.RoleServer
		c.PairedMaster = "master-1"
		c.Scheduler.MaxConcurrentPerHost = 4
		c.Sandbox.Provider = model.SandboxTart
		c.Sandbox.MaxVMs = 2
	})
	origReady := m.ready
	m.ready = func(d *Daemon) {
		origReady(d)
		d.sandboxSettings = func() (config.SandboxConfig, error) {
			return config.SandboxConfig{Provider: model.SandboxTart, MaxVMs: 2}, nil
		}
		d.sandboxes.open = func(model.SandboxProvider) (sandbox.Provider, error) {
			return m.boxes, nil
		}
	}
	m.start()

	m.queue("tart-1", func(r *model.Run) { r.Sandbox.Provider = model.SandboxTart; r.MasterID = "master-1" })
	m.queue("tart-2", func(r *model.Run) { r.Sandbox.Provider = model.SandboxTart; r.MasterID = "master-1" })
	m.queue("tart-3", func(r *model.Run) { r.Sandbox.Provider = model.SandboxTart; r.MasterID = "master-1" })

	m.waitFor("tart-1", model.RunWorking)
	m.waitFor("tart-2", model.RunWorking)
	eventually(t, "third tart run waits on VM limit", func() bool {
		r := m.run("tart-3")
		return r.Status == model.RunQueued && strings.Contains(r.StatusMsg, "tart macOS VM limit reached (2/2)")
	}, func() string {
		r := m.run("tart-3")
		return string(r.Status) + " " + r.StatusMsg
	})
}

func TestTartCountsTrackSendingAndMirroredQueuedAndPreserveMaxActive(t *testing.T) {
	runs := []model.Run{
		{ID: "sending-1", Owner: "pro16", Handoff: model.HandoffSending, Status: model.RunQueued, AssignedHost: "pro16", Sandbox: model.RunSandbox{Provider: model.SandboxTart}},
		{ID: "queued-mirror-1", Owner: "pro16", Status: model.RunQueued, AssignedHost: "pro16", Sandbox: model.RunSandbox{Provider: model.SandboxTart}},
		{ID: "active-local-1", Status: model.RunWorking, AssignedHost: "local", Sandbox: model.RunSandbox{Provider: model.SandboxTart}},
		{ID: "master-queued", Status: model.RunQueued, Sandbox: model.RunSandbox{Provider: model.SandboxTart}},
		{ID: "parked-1", Owner: "pro16", Status: model.RunParked, AssignedHost: "pro16", Sandbox: model.RunSandbox{Provider: model.SandboxTart}},
	}
	counts := tartCountsByHost(runs)
	if counts["pro16"] != 2 || counts["local"] != 1 {
		t.Fatalf("tartCountsByHost = %v, want pro16=2 local=1", counts)
	}

	reported := []model.SandboxStatus{{
		Provider:  model.SandboxTart,
		MaxActive: 1,
		Harnesses: []model.SandboxHarness{{Name: "claude"}, {Name: "codex"}},
	}}
	updated := model.WithSandboxProblem(reported, model.SandboxTart, "codex", "missing codex template")
	if got := serverTartLimit(ipc.ServerState{Sandboxes: updated}); got != 1 {
		t.Fatalf("serverTartLimit after WithSandboxProblem = %d, want 1", got)
	}
}

func TestMasterSchedulerEnforcesTartLimitAcrossSendingAndMirroredQueued(t *testing.T) {
	r := newSandboxRealm(t, func(m *machine, boxes *fakeSandboxes) {
		cfg, err := config.Load(m.home)
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.Update(func(c *config.Config) {
			c.Sandbox.Provider = model.SandboxTart
			c.Sandbox.MaxVMs = 1
			c.Scheduler.MaxConcurrentPerHost = 4
		}); err != nil {
			t.Fatal(err)
		}
		origReady := m.ready
		m.ready = func(d *Daemon) {
			origReady(d)
			d.sandboxes.open = func(model.SandboxProvider) (sandbox.Provider, error) {
				return boxes, nil
			}
		}
	})
	eventually(t, "server1 tart ready with max_active=1", func() bool {
		st := r.master.d.serverLink("server1").Status()
		return st.State == link.Ready && serverTartLimit(st.Server) == 1 && model.SandboxProblem(st.Server.Sandboxes, model.SandboxTart, "claude") == ""
	})

	r.wires["server1"].rule("server.changes", wireRule{dropReply: true})
	r.wires["server1"].rule("server.submit", wireRule{blockRequest: true})
	run1 := r.dispatch("server1")
	r.waitRun(run1.ID, "sending to server1", func(run model.Run) bool {
		return run.Owner == "server1" && run.Handoff == model.HandoffSending && run.Status == model.RunQueued
	})

	run2 := r.dispatch("server1")
	r.queuedFor(run2.ID, "tart macOS VM limit reached (1/1)")
	if _, err := r.servers["server1"].st.GetRun(run2.ID); err == nil {
		t.Fatal("expected second tart run not to be submitted while first run is sending")
	}

	srvRecord := model.Run{
		ID:       run1.ID,
		Project:  run1.Project,
		Harness:  run1.Harness,
		Status:   model.RunQueued,
		Sandbox:  model.RunSandbox{Provider: model.SandboxTart},
		MasterID: testMaster,
		Rev:      1,
	}
	if _, err := r.master.st.AcceptHandoff(run1.ID, store.ServerRef{Alias: "server1", RexHost: "server1"}, r.master.d.serverLink("server1").Status().Epoch, srvRecord); err != nil {
		t.Fatal(err)
	}
	if err := r.client.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.queuedFor(run2.ID, "tart macOS VM limit reached (1/1)")
	if _, err := r.servers["server1"].st.GetRun(run2.ID); err == nil {
		t.Fatal("expected second tart run to stay queued while mirrored run is queued on server1")
	}
}

func TestTartGuestScriptsSourceEnvAndIncludeUsrLocalBin(t *testing.T) {
	home := t.TempDir()
	runDir := filepath.Join(home, "dispatch", "run")
	repoDir := filepath.Join(home, "dispatch", "repo")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	apiKey := "sk-ant-api03-1234567890abcdefghij"
	ghToken := "github_pat_guest_token_99"
	envContent := "export ANTHROPIC_API_KEY=" + sandbox.ShellQuote(apiKey) + "\nexport GITHUB_TOKEN=" + sandbox.ShellQuote(ghToken) + "\n"
	if err := os.WriteFile(filepath.Join(runDir, "tart-env.sh"), []byte(envContent), 0o600); err != nil {
		t.Fatal(err)
	}

	files := map[string]sandbox.File{}
	if err := addFirstRun(files, model.SandboxTart, "claude", home); err != nil {
		t.Fatal(err)
	}
	packed, err := sandbox.Pack(files)
	if err != nil {
		t.Fatal(err)
	}
	unpackCmd := exec.Command("sh", "-c", unpackBoxScript, "unpack", "new")
	unpackCmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	unpackCmd.Stdin = packed
	if out, err := unpackCmd.CombinedOutput(); err != nil {
		t.Fatalf("unpackBoxScript failed: %v\n%s", err, out)
	}
	claudeJSON, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		CustomAPIKeyResponses struct {
			Approved []string `json:"approved"`
		} `json:"customApiKeyResponses"`
	}
	if err := json.Unmarshal(claudeJSON, &parsed); err != nil {
		t.Fatal(err)
	}
	wantSuffix := apiKey[len(apiKey)-20:]
	if len(parsed.CustomAPIKeyResponses.Approved) != 1 || parsed.CustomAPIKeyResponses.Approved[0] != wantSuffix {
		t.Fatalf("approved keys = %v, want [%q]", parsed.CustomAPIKeyResponses.Approved, wantSuffix)
	}

	launchPath := filepath.Join(runDir, "launch.sh")
	launch := boxLaunchScript("start1", []string{"sh", "-c", `printf 'PATH=%s\nTOKEN=%s\n' "$PATH" "$GITHUB_TOKEN"`})
	if err := os.WriteFile(launchPath, []byte(launch), 0o755); err != nil {
		t.Fatal(err)
	}
	launchCmd := exec.Command("sh", launchPath, "start1")
	launchCmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	launchOut, err := launchCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("boxLaunchScript failed: %v\n%s", err, launchOut)
	}
	if !strings.Contains(string(launchOut), "/usr/local/bin") || !strings.Contains(string(launchOut), "TOKEN="+ghToken) {
		t.Fatalf("boxLaunchScript output = %q, want /usr/local/bin and token", string(launchOut))
	}

	shellCmd := exec.Command("sh", "-c", boxShellScript)
	shellCmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	shellCmd.Stdin = strings.NewReader("printf 'SHELL_TOKEN=%s\\nSHELL_PATH=%s\\n' \"${GITHUB_TOKEN:-}\" \"$PATH\"\n")
	shellOut, err := shellCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("boxShellScript failed: %v\n%s", err, shellOut)
	}
	if !strings.Contains(string(shellOut), "SHELL_TOKEN="+ghToken) || !strings.Contains(string(shellOut), "/usr/local/bin") {
		t.Fatalf("boxShellScript output = %q, want GITHUB_TOKEN and /usr/local/bin", string(shellOut))
	}
}
