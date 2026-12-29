package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestWithTheRealOpenShell(t *testing.T) {
	image := os.Getenv("DISPATCH_TEST_OPENSHELL_IMAGE")
	if image == "" {
		t.Skip("DISPATCH_TEST_OPENSHELL_IMAGE is not set")
	}
	ctx := context.Background()
	driver, err := New(model.SandboxOpenShell, OSRunner{}, func() (config.SandboxConfig, error) {
		return config.SandboxConfig{Provider: model.SandboxOpenShell, Memory: "1g", CPUs: 1, Image: map[string]string{"claude": image}}, nil
	})
	must(t, err)
	o, ok := driver.(*OpenShell)
	if !ok {
		t.Fatalf("got %T", driver)
	}
	runner := OSRunner{}
	name := Name(t.TempDir(), "run-real")
	t.Cleanup(func() {
		if err := driver.Remove(context.Background(), name); err != nil {
			t.Error(err)
		}
	})
	for range 2 {
		steps, err := o.Setup(ctx, []string{"claude"}, t.TempDir(), SetupOptions{RebuildImages: true, ReplaceCredentials: true})
		must(t, err)
		for _, step := range steps {
			err := runner.Run(ctx, Call{Name: step.Argv[0], Args: step.Argv[1:], Stdin: strings.NewReader("fake-value-for-a-test\n")})
			if err != nil {
				t.Fatalf("%s: %v", step.Title, err)
			}
		}
	}
	t.Cleanup(func() {
		must(t, driver.Remove(context.Background(), name))
		for _, provider := range []string{githubProvider, "dispatch-claude"} {
			must(t, runner.Run(context.Background(), Call{Name: "openshell", Args: []string{"provider", "delete", provider}}))
			must(t, runner.Run(context.Background(), Call{Name: "openshell", Args: []string{"provider", "profile", "delete", provider}}))
		}
	})
	if problem := Problem(driver.Check(ctx, "claude")); problem != "" {
		t.Fatal(problem)
	}
	again, err := o.Setup(ctx, []string{"claude"}, t.TempDir(), SetupOptions{})
	must(t, err)
	if len(again) != 0 {
		t.Fatalf("a ready machine still plans %q", stepIDs(again))
	}

	s := Spec{Name: name, RunID: "run-real", Agent: "claude", MustExist: true}
	mustFail(t, driver.Restart(ctx, s), ErrGone.Error())
	s.MustExist = false
	must(t, driver.Restart(ctx, s))
	shell := func(script string) string {
		t.Helper()
		out, _, err := driver.Exec(ctx, name, nil, "sh", "-c", script)
		if err != nil {
			t.Fatalf("%s: %v", script, err)
		}
		return strings.TrimSpace(string(out))
	}
	if env := shell("env"); strings.Contains(env, "fake-value") || !strings.Contains(env, "GITHUB_TOKEN=openshell:") {
		t.Fatalf("environment:\n%s", env)
	}
	shell(`touch /var/tmp/x /dev/shm/x && python3 -c 'import pty; pty.openpty()'`)
	packed, err := Pack(map[string]File{"dispatch/run/artifacts/plan.md": {Data: []byte("plan"), Mode: 0o644}})
	must(t, err)
	_, _, err = driver.Exec(ctx, name, packed, "sh", "-c", `tar -xf - -C "$HOME"`)
	must(t, err)
	shell(`cd ~/dispatch/run/artifacts && ln -s /etc/passwd link.md && mkdir sub && (setsid sleep 987 >/dev/null 2>&1 &) && sleep 0.2 && pgrep -f 'sleep 987'`)
	out := filepath.Join(t.TempDir(), "artifacts")
	refused, err := driver.CopyOut(ctx, name, shell("echo $HOME")+"/dispatch/run/artifacts", out, ArtifactLimits)
	must(t, err)
	if names(t, out) != "plan.md" || len(refused) != 2 {
		t.Fatalf("files %s, refused %q", names(t, out), refused)
	}
	if code := shell(`curl -s -o /dev/null -w '%{http_code}' https://api.github.com/user/keys`); code != "403" {
		t.Fatalf("adding an SSH key answered %s", code)
	}
	shell("curl -s -m 5 https://example.com || true")
	var blocked []string
	for range 40 {
		if blocked, err = driver.Blocked(ctx, name); err != nil || slices.Contains(blocked, "example.com") {
			break
		}
		must(t, o.clock.Sleep(ctx, pollEvery))
	}
	must(t, err)
	if !slices.Contains(blocked, "example.com") {
		t.Fatalf("blocked: %q", blocked)
	}

	must(t, driver.Restart(ctx, s))
	if alive := shell("pgrep -f 'sleep 98[7]' || true"); alive != "" {
		t.Fatalf("a process outlived the restart: %s", alive)
	}
	if text := shell("cat ~/dispatch/run/artifacts/plan.md"); text != "plan" {
		t.Fatalf("after a restart the file is %q", text)
	}
	must(t, driver.Stop(ctx, name))
	list, err := driver.List(ctx)
	must(t, err)
	at := slices.IndexFunc(list, func(i Info) bool { return i.Name == name })
	if at < 0 || list[at].Running || list[at].Created.IsZero() {
		t.Fatalf("list: %+v", list)
	}
	must(t, driver.Remove(ctx, name))
	list, err = driver.List(ctx)
	must(t, err)
	if slices.ContainsFunc(list, func(i Info) bool { return i.Name == name }) {
		t.Fatalf("still listed: %+v", list)
	}
}
