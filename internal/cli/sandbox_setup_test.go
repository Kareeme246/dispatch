package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
)

func fakeSandboxTools(t *testing.T, sbx string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "sbx"), []byte("#!/bin/sh\nstate="+bin+"\n"+sbx), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("SSH_CONNECTION", "")
}

const readySbx = `for arg in "$@"; do [ "$arg" = --no-input ] || set -- "$@" "$arg"; shift; done
case "$1 $2" in
'version --json') echo '{"client":{"version":"v99.0.0"}}' ;;
'ls --json') [ -e "$state/signed-out" ] && exit 1; echo '[]' ;;
'policy check') echo '{"allowed":false}' ;;
'settings get') [ "$3" = ssh.agentSocketPath ] || echo false ;;
'secret ls') printf 'github\nanthropic\n' ;;
'template ls') echo 'own:1' ;;
esac
`

func setupDocker(t *testing.T, home string, args ...string) (int, string, []string) {
	t.Helper()
	var out bytes.Buffer
	ran := []string{}
	code := Execute(append([]string{"sandbox", "setup", "docker", "--agent", "claude"}, args...), Options{
		BaseDir: home, Runner: newFakeRunner(), Stdout: &out, Stderr: &out,
		IsInteractive: func() bool { return true },
		Attach: func(_ context.Context, argv []string) error {
			ran = append(ran, strings.Join(argv, " "))
			if argv[0] == "sbx" && argv[1] == "login" {
				return os.Remove(filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "signed-out"))
			}
			return nil
		},
	})
	return code, out.String(), ran
}

func ownImage(t *testing.T) string {
	t.Helper()
	dir := shortBaseDir(t)
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *config.Config) { c.Sandbox.Image = map[string]string{"claude": "own:1"} }); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSandboxSetupSaysThatThereIsNothingToDo(t *testing.T) {
	fakeSandboxTools(t, readySbx)
	_, out, ran := setupDocker(t, ownImage(t))
	if len(ran) != 0 || !strings.Contains(out, "Everything is ready for claude; there was nothing to set up.") || strings.Contains(out, "--rebuild-images") {
		t.Fatalf("ran %q:\n%s", ran, out)
	}
	_, out, ran = setupDocker(t, shortBaseDir(t))
	if len(ran) != 1 || !strings.Contains(ran[0], "docker-image.sh claude") || strings.Contains(out, "Everything is ready for") {
		t.Fatalf("a missing image is built: ran %q:\n%s", ran, out)
	}
}

func TestSandboxSetupSignsInBeforeItAsksWhatIsMissing(t *testing.T) {
	fakeSandboxTools(t, readySbx)
	bin := filepath.SplitList(os.Getenv("PATH"))[0]
	if err := os.WriteFile(filepath.Join(bin, "signed-out"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, out, ran := setupDocker(t, ownImage(t))
	if !slices.Equal(ran, []string{"sbx login"}) || !strings.Contains(out, "Everything is ready for claude") {
		t.Fatalf("ran %q:\n%s", ran, out)
	}
}

func TestOnlyOneSetupOfASandboxToolRunsAtATime(t *testing.T) {
	fakeSandboxTools(t, readySbx)
	home := ownImage(t)
	cfg, err := config.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	release, err := cfg.Lock("sandbox-setup-docker.lock", false)
	if err != nil {
		t.Fatal(err)
	}
	code, out, ran := setupDocker(t, home)
	if code != 1 || len(ran) != 0 || !strings.Contains(out, "another docker sandbox setup is running") {
		t.Fatalf("code %d, ran %q:\n%s", code, ran, out)
	}
	release()
	if _, out, _ := setupDocker(t, home); !strings.Contains(out, "Everything is ready") {
		t.Fatalf("after the other one ended:\n%s", out)
	}
}
