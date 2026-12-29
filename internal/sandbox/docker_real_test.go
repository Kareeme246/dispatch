package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestWithTheRealDocker(t *testing.T) {
	image := os.Getenv("DISPATCH_TEST_DOCKER_IMAGE")
	if image == "" {
		t.Skip("DISPATCH_TEST_DOCKER_IMAGE is not set")
	}
	ctx := context.Background()
	driver, err := New(model.SandboxDocker, OSRunner{}, func() (config.SandboxConfig, error) {
		return config.SandboxConfig{Provider: model.SandboxDocker, Memory: "2g", CPUs: 2, Image: map[string]string{"claude": image}}, nil
	})
	must(t, err)
	if problem := Problem(driver.Check(ctx, "claude")); problem != "" {
		t.Fatal(problem)
	}
	name := Name(t.TempDir(), "run-real")
	t.Cleanup(func() {
		if err := driver.Remove(context.Background(), name); err != nil {
			t.Error(err)
		}
	})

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
	if env := shell("env"); strings.Contains(env, "fake-value") || strings.Contains(env, "SSH_AUTH_SOCK=") {
		t.Fatalf("environment:\n%s", env)
	}
	if sshOut := shell("ssh-add -l 2>&1 || true"); strings.Contains(sshOut, "SHA256:") {
		t.Fatalf("ssh agent was exposed: %s", sshOut)
	}
	if mounts := shell("grep -i /Users /proc/mounts || true"); mounts != "" {
		t.Fatalf("host path mounted: %s", mounts)
	}
	packed, err := Pack(map[string]File{"dispatch/run/artifacts/plan.md": {Data: []byte("plan"), Mode: 0o644}})
	must(t, err)
	_, _, err = driver.Exec(ctx, name, packed, "sh", "-c", `tar -xf - -C "$HOME"`)
	must(t, err)
	shell(`cd ~/dispatch/run/artifacts && ln -s /etc/passwd link.md && mkdir sub && (setsid sleep 987 >/dev/null 2>&1 &) && sleep 0.2 && pgrep -f 'sleep 98[7]'`)
	out := filepath.Join(t.TempDir(), "artifacts")
	refused, err := driver.CopyOut(ctx, name, shell("echo $HOME")+"/dispatch/run/artifacts", out, ArtifactLimits)
	must(t, err)
	if names(t, out) != "plan.md" || len(refused) != 2 {
		t.Fatalf("files %s, refused %q", names(t, out), refused)
	}
	if code := shell(`curl -s -m 5 -o /dev/null -w '%{http_code}' https://mcp-proxy.anthropic.com`); code != "403" {
		t.Fatalf("mcp-proxy.anthropic.com answered %s", code)
	}
	if code := shell(`curl -s -m 5 -o /dev/null -w '%{http_code}' https://example.com`); code != "403" {
		t.Fatalf("example.com answered %s", code)
	}
	if code := shell(`curl -s -m 5 -o /dev/null -w '%{http_code}' https://github.com`); code != "200" {
		t.Fatalf("github.com answered %s", code)
	}
	var blocked []string
	for range 20 {
		blocked, err = driver.Blocked(ctx, name)
		if err != nil || (slices.Contains(blocked, "example.com") && slices.Contains(blocked, connectorHost)) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	must(t, err)
	if !slices.Contains(blocked, "example.com") || !slices.Contains(blocked, connectorHost) {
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
