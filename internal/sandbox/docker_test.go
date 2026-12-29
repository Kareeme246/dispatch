package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
)

type fakeSbx struct {
	boxes    []string
	calls    []string
	fail     map[string]error
	settings map[string]string
	policy   map[string]string
	images   string
	secrets  string
	version  string
	missing  bool
}

func newFakeSbx() *fakeSbx {
	return &fakeSbx{
		fail: map[string]error{},
		settings: map[string]string{
			"browser.enabled":            "false",
			"claude.chrome":              "false",
			"clipboard.imagePaste":       "false",
			"clipboard.textCopy":         "false",
			"ssh.agentForwardingEnabled": "false",
		},
		policy: map[string]string{}, images: builtImage("claude") + "\n", secrets: "github\nanthropic\n", version: "v0.57.0",
	}
}

func (f *fakeSbx) LookPath(file string) (string, error) {
	if f.missing {
		return "", errors.New("not found")
	}
	return "/opt/bin/" + file, nil
}

func (f *fakeSbx) Run(_ context.Context, call Call) error {
	args := slices.DeleteFunc(slices.Clone(call.Args), func(arg string) bool { return arg == "--no-input" })
	line := strings.Join(args, " ")
	f.calls = append(f.calls, line)
	for prefix, err := range f.fail {
		if strings.HasPrefix(line, prefix) {
			return err
		}
	}
	out := ""
	switch args[0] {
	case "version":
		out = fmt.Sprintf(`{"client":{"version":%q},"server":{"state":"unavailable"}}`, f.version)
	case "ls":
		list := []dockerSandbox{}
		for _, name := range f.boxes {
			list = append(list, dockerSandbox{Name: name, Status: "running", Created: "2026-12-29T04:30:05Z"})
		}
		raw, _ := json.Marshal(list)
		out = string(raw)
	case "create":
		f.boxes = append(f.boxes, args[2])
	case "rm":
		f.boxes = slices.DeleteFunc(f.boxes, func(name string) bool { return name == args[2] })
	case "settings":
		out = f.settings[args[2]] + "\n"
	case "policy":
		switch args[1] {
		case "check":
			out = `{"allowed":false}`
			if answer, ok := f.policy[args[4]]; ok {
				out = answer
			}
		case "log":
			out = `{"allowed":[{"host":"github.com:443"}],"blocked":[{"host":"example.com:443"},{"host":"example.com:80"}]}`
		}
	case "template":
		out = f.images
	case "secret":
		out = f.secrets
	}
	if call.Stdout != nil {
		_, _ = io.WriteString(call.Stdout, out)
	}
	return nil
}

func dockerWith(f *fakeSbx, settings config.SandboxConfig) *Docker {
	return &Docker{tool: tool{name: "sbx", runner: f}, settings: func() (config.SandboxConfig, error) { return settings, nil }}
}

func (f *fakeSbx) without(prefix string) []string {
	return slices.DeleteFunc(slices.Clone(f.calls), func(line string) bool { return strings.HasPrefix(line, prefix) })
}

func TestDockerRestartCreatesOnceAndOtherwiseStopsBeforeStarting(t *testing.T) {
	f, ctx := newFakeSbx(), context.Background()
	d := dockerWith(f, config.SandboxConfig{AllowHosts: []string{"registry.example.com"}})
	spec := Spec{Name: boxName, RunID: "run-1", Agent: "claude", MustExist: true}
	if err := d.Restart(ctx, spec); !errors.Is(err, ErrGone) || len(f.without("ls")) != 0 {
		t.Fatalf("a sandbox that must exist: %v, %q", err, f.calls)
	}
	spec.MustExist = false
	must(t, d.Restart(ctx, spec))
	calls := f.without("ls")
	want := "create --name " + boxName + " --template " + builtImage("claude") + " --skills=off --static-mcp none --memory 8g --cpus 4 --deny-network mcp-proxy.anthropic.com --pull never claude"
	if len(calls) != 4 || calls[0] != want || !strings.HasPrefix(calls[1], "policy allow network --sandbox "+boxName) || !strings.HasSuffix(calls[1], ",registry.example.com") {
		t.Fatalf("calls:\n%s", strings.Join(calls, "\n"))
	}
	if calls[2] != "run --detach --name "+boxName || calls[3] != "exec "+boxName+" true" {
		t.Fatalf("calls:\n%s", strings.Join(calls, "\n"))
	}
	f.calls = nil
	must(t, d.Restart(ctx, spec))
	if got := strings.Join(f.without("ls"), "; "); got != "stop "+boxName+"; run --detach --name "+boxName+"; exec "+boxName+" true" {
		t.Fatalf("second start: %s", got)
	}
}

func TestDockerRestartFailsWhenAStepFails(t *testing.T) {
	for _, step := range []string{"ls", "create", "policy allow", "run", "exec", "stop"} {
		f := newFakeSbx()
		if step == "stop" {
			f.boxes = []string{boxName}
		}
		f.fail[step] = &ExitError{Code: 1, Stderr: "not signed in"}
		err := dockerWith(f, config.SandboxConfig{}).Restart(context.Background(), Spec{Name: boxName, Agent: "claude"})
		if err == nil || !strings.Contains(err.Error(), "not signed in") {
			t.Fatalf("%s: %v", step, err)
		}
		if step == "policy allow" && len(f.boxes) != 0 {
			t.Fatal("a sandbox without its network rules was kept")
		}
	}
}

func TestDockerCheckRefusesWhatItCannotTell(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*fakeSbx)
		want   string
	}{
		"ready":          {func(*fakeSbx) {}, ""},
		"missing":        {func(f *fakeSbx) { f.missing = true }, "sbx is not installed"},
		"old":            {func(f *fakeSbx) { f.version = "v0.56.9" }, "too old"},
		"signed out":     {func(f *fakeSbx) { f.fail["ls"] = &ExitError{Code: 1, Stderr: "You are not authenticated to Docker"} }, "run 'sbx login'"},
		"browser":        {func(f *fakeSbx) { f.settings["browser.enabled"] = "true" }, "sbx settings set browser.enabled false"},
		"no answer":      {func(f *fakeSbx) { f.settings["claude.chrome"] = "" }, "claude.chrome"},
		"ssh forwarding": {func(f *fakeSbx) { f.settings["ssh.agentForwardingEnabled"] = "true" }, "sbx settings set ssh.agentForwardingEnabled false && sbx daemon restart"},
		"ssh agent":      {func(f *fakeSbx) { f.settings["ssh.agentSocketPath"] = "/tmp/agent" }, "sbx settings unset ssh.agentSocketPath && sbx daemon restart"},
		"open":           {func(f *fakeSbx) { f.policy["dispatch-check.example.com"] = `{"decision":"allow"}` }, "reach every host"},
		"host":           {func(f *fakeSbx) { f.policy["host.docker.internal:80"] = `{"allowed":true}` }, "reach this machine"},
		"policy shape":   {func(f *fakeSbx) { f.policy["localhost:80"] = `{"result":"?"}` }, "does not say whether the network is closed"},
		"image":          {func(f *fakeSbx) { f.images = "other:1\n" }, "--agent claude"},
		"no github":      {func(f *fakeSbx) { f.secrets = "anthropic\n" }, "GitHub credential"},
		"no credential":  {func(f *fakeSbx) { f.secrets = "github\n" }, "claude credential"},
	} {
		f := newFakeSbx()
		c.change(f)
		got := Problem(dockerWith(f, config.SandboxConfig{}).Check(context.Background(), "claude"))
		if (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestDockerRemoveListAndBlocked(t *testing.T) {
	f, ctx := newFakeSbx(), context.Background()
	f.boxes = []string{"mine", boxName}
	d := dockerWith(f, config.SandboxConfig{})
	list, err := d.List(ctx)
	must(t, err)
	if len(list) != 1 || list[0].Name != boxName || list[0].Created.IsZero() {
		t.Fatalf("list %+v", list)
	}
	blocked, err := d.Blocked(ctx, boxName)
	must(t, err)
	if !slices.Equal(blocked, []string{"example.com"}) {
		t.Fatalf("blocked %q", blocked)
	}
	must(t, d.Remove(ctx, boxName))
	must(t, d.Remove(ctx, boxName))
	mustFail(t, d.Remove(ctx, "mine"), "not the name")
	if !slices.Equal(f.boxes, []string{"mine"}) {
		t.Fatalf("left %q", f.boxes)
	}
}

func stepIDs(steps []Step) []string {
	ids := []string{}
	for _, step := range steps {
		ids = append(ids, step.ID)
	}
	return ids
}

func TestDockerSetupPlansOnlyWhatIsMissing(t *testing.T) {
	cases := map[string]struct {
		spoil func(f *fakeSbx)
		opts  SetupOptions
		want  []string
	}{
		"all is ready":        {want: []string{}},
		"rebuild":             {opts: SetupOptions{RebuildImages: true}, want: []string{"image"}},
		"replace credentials": {opts: SetupOptions{ReplaceCredentials: true}, want: []string{"github", "anthropic"}},
		"no image":            {spoil: func(f *fakeSbx) { f.images = "" }, want: []string{"image"}},
		"no credential":       {spoil: func(f *fakeSbx) { f.secrets = "github\n" }, want: []string{"anthropic"}},
		"open setting":        {spoil: func(f *fakeSbx) { f.settings["browser.enabled"] = "true" }, want: []string{"access"}},
		"open network":        {spoil: func(f *fakeSbx) { f.policy["localhost:80"] = `{"allowed":true}` }, want: []string{"network"}},
		"not signed in":       {spoil: func(f *fakeSbx) { f.fail["ls"] = errors.New("not signed in") }, want: []string{LoginStep}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeSbx()
			if tc.spoil != nil {
				tc.spoil(f)
			}
			steps, err := dockerWith(f, config.SandboxConfig{}).Setup(context.Background(), []string{"claude"}, t.TempDir(), tc.opts)
			must(t, err)
			if got := stepIDs(steps); !slices.Equal(got, tc.want) {
				t.Fatalf("steps %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDockerSetupPlansNothingWhenSbxCannotBeAsked(t *testing.T) {
	for call, opts := range map[string]SetupOptions{
		"ls":          {AfterLogin: true},
		"template ls": {},
		"secret ls":   {},
	} {
		f := newFakeSbx()
		f.fail[call] = errors.New("no answer")
		steps, err := dockerWith(f, config.SandboxConfig{}).Setup(context.Background(), []string{"claude"}, t.TempDir(), opts)
		if err == nil || !strings.Contains(err.Error(), "no answer") || len(steps) != 0 {
			t.Fatalf("%s: steps %q, error %v", call, stepIDs(steps), err)
		}
	}
}

func TestDockerSetupLeavesAnOwnImageAlone(t *testing.T) {
	f := newFakeSbx()
	settings := config.SandboxConfig{Image: map[string]string{"claude": "own:1"}}
	steps, err := dockerWith(f, settings).Setup(context.Background(), []string{"claude"}, t.TempDir(), SetupOptions{RebuildImages: true})
	must(t, err)
	if len(steps) != 0 {
		t.Fatalf("steps %q", stepIDs(steps))
	}
}

func TestTheDockerSetupScriptsRun(t *testing.T) {
	dir := t.TempDir()
	must(t, writeAssets(dir, "docker-image.sh", "docker-access.sh", "docker-credential.sh", "install.sh"))
	run := scriptsWith(t, dir, "sbx", "case \"$1 $2\" in 'settings get') echo true;; esac")
	got := run("", "docker-image.sh", "claude", "claude", "img:1", "github.com", filepath.Join(dir, "install.sh"))
	if !strings.Contains(got, "template save dsp-setup-claude img:1\nrm --force dsp-setup-claude\n") {
		t.Fatalf("image:\n%s", got)
	}
	if got = run("n\nn\nn\nn\nn\nn\n", "docker-access.sh", "settings"); strings.Contains(got, " set ") || strings.Contains(got, "unset") || strings.Contains(got, "daemon restart") {
		t.Fatalf("a refused change was made:\n%s", got)
	}
	if got = run("y\ny\ny\ny\ny\ny\n", "docker-access.sh", "settings"); !strings.Contains(got, "settings set browser.enabled false") || !strings.Contains(got, "settings set ssh.agentForwardingEnabled false") || !strings.Contains(got, "settings unset ssh.agentSocketPath") || !strings.Contains(got, "daemon restart") {
		t.Fatalf("access:\n%s", got)
	}
	if got = run("gh\n", "docker-credential.sh", "github"); got != "secret set github --command gh auth token --refresh on-demand\n" {
		t.Fatalf("credential: %s", got)
	}
}
