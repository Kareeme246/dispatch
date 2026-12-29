package sandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"gopkg.in/yaml.v3"
)

func TestOnlyAKnownProviderGivesADriver(t *testing.T) {
	for _, provider := range []model.SandboxProvider{"", model.SandboxNone, "podman"} {
		if driver, err := New(provider, newFakeTool(), nil); err == nil || driver != nil {
			t.Fatalf("%q gave driver %v, error %v", provider, driver, err)
		}
	}
}

func TestNamesFitOpenShellAndDifferByHomeAndRun(t *testing.T) {
	a := Name("/tmp/a", "run-1")
	must(t, ValidName(a))
	if len(a) != 19 {
		t.Fatalf("%q has %d characters, and OpenShell takes at most 19", a, len(a))
	}
	if a == Name("/tmp/b", "run-1") || a == Name("/tmp/a", "run-2") || a != Name("/tmp/a", "run-1") {
		t.Fatal("a name must depend on the home and the run, and on nothing else")
	}
	for _, name := range []string{"", "t5", "dsp-", "--all", "dsp-aaaaaa-bbbbbbbb --all"} {
		if ValidName(name) == nil {
			t.Fatalf("%q was accepted", name)
		}
	}
}

func TestRestartCreatesOnceAndOtherwiseStopsBeforeStarting(t *testing.T) {
	f := newFakeTool()
	o := openShellWith(f)
	must(t, o.Restart(context.Background(), spec()))
	must(t, o.Restart(context.Background(), spec()))
	if f.count("openshell sandbox create") != 1 {
		t.Fatalf("calls: %q", f.calls)
	}
	stop := slices.Index(f.calls, "openshell sandbox stop "+boxName)
	start := slices.Index(f.calls, "openshell sandbox start "+boxName)
	if stop < 0 || start < stop {
		t.Fatalf("a running sandbox must be stopped before it is started: %q", f.calls)
	}
}

func TestRestartByPhase(t *testing.T) {
	cases := map[string]struct {
		phases       []string
		create, stop int
		mustExist    bool
		want         string
	}{
		"still starting":        {phases: []string{"Provisioning", "Starting", "Ready"}, stop: 1},
		"broken":                {phases: []string{"Error"}, stop: 1},
		"gone after deleting":   {phases: []string{"Deleting", ""}, create: 1},
		"never settles":         {phases: []string{"Deleting"}, want: "is still deleting"},
		"gone but must exist":   {phases: []string{"Deleting", ""}, mustExist: true, want: ErrGone.Error()},
		"stopped by the reboot": {phases: []string{"Stopped"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeTool()
			f.phases[boxName] = tc.phases
			s := spec()
			s.MustExist = tc.mustExist
			err := openShellWith(f).Restart(context.Background(), s)
			if tc.want != "" {
				mustFail(t, err, tc.want)
			} else {
				must(t, err)
			}
			if f.count("openshell sandbox create") != tc.create || f.count("openshell sandbox stop") != tc.stop {
				t.Fatalf("calls: %q", f.calls)
			}
		})
	}
}

func TestRestartFailsWhenAStepFails(t *testing.T) {
	for _, step := range []string{"sandbox list", "sandbox stop", "sandbox start", "sandbox exec"} {
		f := newFakeTool()
		f.phases[boxName] = []string{"Ready"}
		f.fail["openshell "+step] = &ExitError{Code: 1, Stderr: "boom"}
		mustFail(t, openShellWith(f).Restart(context.Background(), spec()), "boom")
		if step == "sandbox stop" && f.count("openshell sandbox start") != 0 {
			t.Fatal("started a sandbox that could not be stopped")
		}
	}
	f := newFakeTool()
	o := openShellWith(f)
	o.settings = func() (config.SandboxConfig, error) { return config.SandboxConfig{}, errors.New("unreadable") }
	mustFail(t, o.Restart(context.Background(), spec()), "unreadable")
	if len(f.calls) != 0 {
		t.Fatalf("calls: %q", f.calls)
	}
}

func TestCreateUsesTheMachinesOwnLimitsAndAStrictPolicy(t *testing.T) {
	f := newFakeTool()
	o := openShellWith(f)
	o.settings = func() (config.SandboxConfig, error) {
		return config.SandboxConfig{Provider: model.SandboxOpenShell, Memory: "4096m", CPUs: 2, Image: map[string]string{"claude": "mine:1"}}, nil
	}
	must(t, o.Restart(context.Background(), spec()))
	at := slices.IndexFunc(f.calls, func(line string) bool { return strings.HasPrefix(line, "openshell sandbox create") })
	for _, want := range []string{
		"--from mine:1 ", "--memory 4096Mi ", "--cpu 2 ", "--provider dispatch-github --provider dispatch-claude ",
		"--no-auto-providers ", "--label dispatch-run=run-1 ", "-- sleep infinity",
	} {
		if !strings.Contains(f.calls[at], want) {
			t.Fatalf("create has no %q: %s", want, f.calls[at])
		}
	}
	policy, err := buildPolicy([]string{"pypi.org", "registry.example.com:8443"})
	must(t, err)
	for _, want := range []string{"compatibility: hard_requirement", "enforcement: enforce", "host: registry.example.com", "port: 8443"} {
		if !strings.Contains(string(policy), want) {
			t.Fatalf("policy has no %q:\n%s", want, policy)
		}
	}
	if strings.Count(string(policy), "host: pypi.org") != 1 || strings.Contains(string(policy), "enforcement: audit") {
		t.Fatalf("policy:\n%s", policy)
	}
}

func TestStopAndRemoveOfASandboxThatIsGone(t *testing.T) {
	f := newFakeTool()
	o := openShellWith(f)
	must(t, o.Stop(context.Background(), boxName))
	must(t, o.Remove(context.Background(), boxName))
	if f.count("openshell sandbox stop")+f.count("openshell sandbox delete") != 0 {
		t.Fatalf("calls: %q", f.calls)
	}
	f.fail["openshell sandbox list"] = errors.New("no gateway")
	mustFail(t, o.Stop(context.Background(), boxName), "no gateway")
	mustFail(t, o.Remove(context.Background(), boxName), "no gateway")
}

func TestNoCallAcceptsAnotherSandbox(t *testing.T) {
	f := newFakeTool()
	f.phases["t5"] = []string{"Ready"}
	o := openShellWith(f)
	ctx := context.Background()
	_, _, execErr := o.Exec(ctx, "t5", nil, "true")
	_, copyErr := o.CopyOut(ctx, "t5", "/x", t.TempDir(), ArtifactLimits)
	_, termErr := o.TerminalCommand("t5", "sh")
	s := spec()
	s.Name = "t5"
	for _, err := range []error{execErr, copyErr, termErr, o.Stop(ctx, "t5"), o.Remove(ctx, "t5"), o.Restart(ctx, s)} {
		mustFail(t, err, "not the name of a dispatch sandbox")
	}
	list, err := o.List(ctx)
	must(t, err)
	if len(list) != 0 || len(f.calls) != 1 {
		t.Fatalf("list %v, calls %q", list, f.calls)
	}
}

func TestTheCheckNamesTheFirstProblem(t *testing.T) {
	cases := map[string]struct {
		spoil func(f *fakeTool)
		id    string
	}{
		"not installed":        {func(f *fakeTool) { f.missing = []string{"openshell"} }, "tool"},
		"too old":              {func(f *fakeTool) { f.version = "openshell 0.1.9" }, "tool"},
		"no gateway":           {func(f *fakeTool) { f.status = "disconnected" }, "gateway"},
		"no driver":            {func(f *fakeTool) { f.drivers = "[]" }, "driver"},
		"no image":             {func(f *fakeTool) { f.noImage = true }, "image"},
		"no docker":            {func(f *fakeTool) { f.fail["docker image ls"] = errors.New("refused") }, "image"},
		"no github credential": {func(f *fakeTool) { f.creds = []string{"dispatch-claude"} }, "github"},
		"no agent credential":  {func(f *fakeTool) { f.creds = []string{githubProvider} }, "agent-credential"},
		"credentials unknown":  {func(f *fakeTool) { f.fail["openshell provider list"] = errors.New("denied") }, "github"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeTool()
			tc.spoil(f)
			results := openShellWith(f).Check(context.Background(), "claude")
			at := slices.IndexFunc(results, func(r CheckResult) bool { return !r.OK })
			if at < 0 || results[at].ID != tc.id || Problem(results) == "" {
				t.Fatalf("results: %+v", results)
			}
		})
	}
	if problem := Problem(openShellWith(newFakeTool()).Check(context.Background(), "claude")); problem != "" {
		t.Fatalf("a ready machine reported %q", problem)
	}
	if Problem(nil) == "" || Problem(openShellWith(newFakeTool()).Check(context.Background(), "pi")) == "" {
		t.Fatal("nothing checked and an unknown agent must not pass")
	}
}

func TestTheTerminalCommandLeavesTheSSHAgentAndThePaneBehind(t *testing.T) {
	t.Setenv("OSC7577_TOKEN", "secret")
	t.Setenv("REX_BLOCK", "block:1")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent")
	cmd, err := openShellWith(newFakeTool()).TerminalCommand(boxName, "sh", "launch.sh")
	must(t, err)
	line := strings.Join(cmd, " ")
	if !strings.HasPrefix(line, "/usr/bin/env -u SSH_AUTH_SOCK ") || !strings.Contains(line, `'--no-login-shell' '--' env LANG=C.UTF-8 TERM=`) || !strings.HasSuffix(line, ` 'sh' 'launch.sh'`) {
		t.Fatalf("command: %s", line)
	}
	for _, leak := range []string{"OSC7577", "REX_", "/tmp/agent"} {
		if strings.Contains(line, leak) {
			t.Fatalf("command has %s: %s", leak, line)
		}
	}
}

func TestBlockedHostsAreReadFromTheLog(t *testing.T) {
	f := newFakeTool()
	o := openShellWith(f)
	log := "[1] [sandbox] [OCSF ] [ocsf] NET:REFUSE [MED] DENIED example.com [reason:policy_dns_ineligible]\n" +
		"[1] [sandbox] [OCSF ] [ocsf] NET:OPEN [MED] DENIED /usr/bin/curl(64) -> example.org:443 [policy:- engine:opa]\n" +
		"[1] [sandbox] [OCSF ] [ocsf] NET:OPEN [INFO] ALLOWED /usr/bin/curl(70) -> api.github.com:443 [policy:x]\n"
	o.tool.runner = printing{f, log}
	hosts, err := o.Blocked(context.Background(), boxName)
	must(t, err)
	if !slices.Equal(hosts, []string{"example.com", "example.org"}) {
		t.Fatalf("hosts: %q", hosts)
	}
}

type printing struct {
	*fakeTool
	text string
}

func (p printing) Run(_ context.Context, call Call) error {
	_, err := io.WriteString(call.Stdout, p.text)
	return err
}

func TestSetupStepsNeverHoldASecretAndBuildOnlyOurImages(t *testing.T) {
	f := newFakeTool()
	f.noImage = true
	o := openShellWith(f)
	dir := t.TempDir()
	steps, err := o.Setup(context.Background(), []string{"claude", "codex"}, dir, SetupOptions{ReplaceCredentials: true})
	must(t, err)
	ids := []string{}
	for _, step := range steps {
		ids = append(ids, step.ID)
	}
	want := []string{"image", "image", "profile", "profile", "profile", githubProvider, "dispatch-claude", "dispatch-codex"}
	if !slices.Equal(ids, want) {
		t.Fatalf("steps: %q", ids)
	}
	profile, err := os.ReadFile(dir + "/dispatch-github.yaml")
	must(t, err)
	for _, need := range []string{"stable_placeholder: true", "/repos/*/*/hooks", "/user/keys", "/repos/*/*/actions/runners"} {
		if !strings.Contains(string(profile), need) {
			t.Fatalf("the GitHub profile has no %q", need)
		}
	}
	if strings.Contains(string(asset("dispatch-claude.yaml")), "mcp-proxy") {
		t.Fatal("the Claude profile opens the user's connectors")
	}
}

func asTheGatewayExports(t *testing.T, provider string) string {
	t.Helper()
	var profile struct {
		Credentials []map[string]any `yaml:"credentials"`
		Rest        map[string]any   `yaml:",inline"`
	}
	must(t, yaml.Unmarshal(asset(provider+".yaml"), &profile))
	profile.Rest["resource_version"], profile.Rest["source"], profile.Rest["scope"] = 3, "user", "workspace"
	profile.Rest["description"], profile.Rest["inference_capable"] = "", false
	for _, credential := range profile.Credentials {
		credential["description"], credential["query_param"] = "", ""
	}
	out, err := yaml.Marshal(profile)
	must(t, err)
	return string(out)
}

func readyOpenShell(t *testing.T) *fakeTool {
	t.Helper()
	f := newFakeTool()
	f.exports = map[string]string{}
	for _, provider := range []string{githubProvider, "dispatch-claude"} {
		f.exports[provider] = asTheGatewayExports(t, provider)
	}
	return f
}

func TestOpenShellSetupPlansOnlyWhatIsMissing(t *testing.T) {
	cases := map[string]struct {
		spoil func(f *fakeTool)
		opts  SetupOptions
		want  []string
	}{
		"all is ready":        {want: []string{}},
		"rebuild":             {opts: SetupOptions{RebuildImages: true}, want: []string{"image"}},
		"replace credentials": {opts: SetupOptions{ReplaceCredentials: true}, want: []string{githubProvider, "dispatch-claude"}},
		"no image":            {spoil: func(f *fakeTool) { f.noImage = true }, want: []string{"image"}},
		"no credential":       {spoil: func(f *fakeTool) { f.creds = []string{githubProvider} }, want: []string{"dispatch-claude"}},
		"no profile":          {spoil: func(f *fakeTool) { delete(f.exports, "dispatch-claude") }, want: []string{"profile"}},
		"older network rules": {spoil: func(f *fakeTool) {
			f.exports[githubProvider] = strings.Replace(f.exports[githubProvider], "/user/keys", "/user/other", 1)
		}, want: []string{"profile"}},
		"an extra permission": {spoil: func(f *fakeTool) {
			f.exports["dispatch-claude"] += "extra_access: full\n"
		}, want: []string{"profile"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := readyOpenShell(t)
			if tc.spoil != nil {
				tc.spoil(f)
			}
			steps, err := openShellWith(f).Setup(context.Background(), []string{"claude"}, t.TempDir(), tc.opts)
			must(t, err)
			if got := stepIDs(steps); !slices.Equal(got, tc.want) {
				t.Fatalf("steps %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOpenShellSetupPlansNothingWhenDockerCannotBeAsked(t *testing.T) {
	f := readyOpenShell(t)
	f.fail["docker image ls"] = errors.New("no answer")
	steps, err := openShellWith(f).Setup(context.Background(), []string{"claude"}, t.TempDir(), SetupOptions{})
	if err == nil || !strings.Contains(err.Error(), "no answer") || len(steps) != 0 {
		t.Fatalf("steps %q, error %v", stepIDs(steps), err)
	}
}
