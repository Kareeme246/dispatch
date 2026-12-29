package sandbox

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
)

type fakeFileInfo struct {
	name string
	mode os.FileMode
	uid  uint32
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() os.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return &syscall.Stat_t{Uid: f.uid} }

type tartFakeRunner struct {
	calls  []string
	handle func(ctx context.Context, call Call) error
}

func (r *tartFakeRunner) LookPath(file string) (string, error) {
	return "/opt/homebrew/bin/" + file, nil
}

func (r *tartFakeRunner) Run(ctx context.Context, call Call) error {
	r.calls = append(r.calls, call.Name+" "+strings.Join(call.Args, " "))
	if r.handle != nil {
		return r.handle(ctx, call)
	}
	return nil
}

func tartWith(r Runner, settings config.SandboxConfig) *Tart {
	t := newTart(r, func() (config.SandboxConfig, error) { return settings, nil })
	t.clock = &fakeClock{now: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}
	t.goos, t.goarch = "darwin", "arm64"
	t.statFile = func(string) (os.FileInfo, error) {
		return fakeFileInfo{name: "softnet", mode: os.ModeSetuid | 0o755}, nil
	}
	t.hasSecret = func(context.Context, string) (bool, error) { return true, nil }
	t.readSecret = func(_ context.Context, service string) (string, error) { return "tok-" + service, nil }
	t.startDetached = func(context.Context, string) (<-chan error, error) { return make(chan error, 1), nil }
	return t
}

func TestTartCheckReportsPlatformToolSoftnetImageAndCredentials(t *testing.T) {
	img := builtTartImage("claude", (config.SandboxConfig{}).TartBase())

	nonMac := tartWith(&tartFakeRunner{}, config.SandboxConfig{Provider: modelProviderTart})
	nonMac.goos = "linux"
	if got := Problem(nonMac.Check(context.Background(), "claude")); !strings.Contains(got, "Apple Silicon macOS") {
		t.Fatalf("non-mac check: %q", got)
	}

	f := &tartFakeRunner{
		handle: func(_ context.Context, call Call) error {
			switch strings.Join(call.Args, " ") {
			case "--version":
				_, _ = io.WriteString(call.Stdout, "2.22.0\n")
			case "list --format json":
				_, _ = io.WriteString(call.Stdout, `[{"Source":"local","Name":"`+img+`","State":"stopped","Running":false}]`)
			}
			return nil
		},
	}
	ready := tartWith(f, config.SandboxConfig{Provider: modelProviderTart})
	if got := Problem(ready.Check(context.Background(), "claude")); got != "" {
		t.Fatalf("expected ready tart check, got %q", got)
	}

	noSUID := tartWith(f, config.SandboxConfig{Provider: modelProviderTart})
	noSUID.statFile = func(string) (os.FileInfo, error) { return fakeFileInfo{name: "softnet", mode: 0o755}, nil }
	if got := Problem(noSUID.Check(context.Background(), "claude")); !strings.Contains(got, "SUID") {
		t.Fatalf("expected SUID failure, got %q", got)
	}

	nonRootSUID := tartWith(f, config.SandboxConfig{Provider: modelProviderTart})
	nonRootSUID.statFile = func(string) (os.FileInfo, error) {
		return fakeFileInfo{name: "softnet", mode: os.ModeSetuid | 0o755, uid: 501}, nil
	}
	if got := Problem(nonRootSUID.Check(context.Background(), "claude")); !strings.Contains(got, "chown root:wheel") {
		t.Fatalf("expected non-root SUID failure, got %q", got)
	}
	if steps, err := nonRootSUID.Setup(context.Background(), []string{"claude"}, t.TempDir(), SetupOptions{}); err != nil || len(steps) == 0 || steps[0].ID != "softnet" {
		t.Fatalf("expected softnet setup step for non-root SUID, steps=%+v err=%v", steps, err)
	}

	changedBase := tartWith(f, config.SandboxConfig{Provider: modelProviderTart, TartBaseImage: "ghcr.io/cirruslabs/macos-tahoe-xcode:latest"})
	if got := Problem(changedBase.Check(context.Background(), "claude")); !strings.Contains(got, "missing or out of date") {
		t.Fatalf("expected changed tart_base_image to invalidate old template, got %q", got)
	}

	missingSecret := tartWith(f, config.SandboxConfig{Provider: modelProviderTart})
	missingSecret.hasSecret = func(_ context.Context, service string) (bool, error) { return service != "dispatch-tart-github", nil }
	if got := Problem(missingSecret.Check(context.Background(), "claude")); !strings.Contains(got, "GitHub credential") {
		t.Fatalf("expected missing github credential, got %q", got)
	}
}

const modelProviderTart = "tart"

func TestTartRestartClonesConfiguresInjectsSecretsAndStops(t *testing.T) {
	var injected string
	listed := `[]`
	f := &tartFakeRunner{
		handle: func(_ context.Context, call Call) error {
			args := strings.Join(call.Args, " ")
			switch {
			case args == "list --format json":
				_, _ = io.WriteString(call.Stdout, listed)
			case strings.HasPrefix(args, "clone "):
				listed = `[{"Source":"local","Name":"` + boxName + `","State":"running","Running":true}]`
			case strings.HasPrefix(args, "exec -i "+boxName+" sh -c "):
				raw, _ := io.ReadAll(call.Stdin)
				injected = string(raw)
			case args == "delete "+boxName:
				listed = `[]`
			}
			return nil
		},
	}

	startedName := ""
	tt := tartWith(f, config.SandboxConfig{Provider: modelProviderTart, Memory: "12g", CPUs: 6})
	tt.startDetached = func(_ context.Context, name string) (<-chan error, error) {
		startedName = name
		return make(chan error, 1), nil
	}

	must(t, tt.Restart(context.Background(), Spec{Name: boxName, RunID: "run-1", Agent: "claude"}))
	if startedName != boxName {
		t.Fatalf("started %q, want %q", startedName, boxName)
	}
	if !slices.Contains(f.calls, "tart set "+boxName+" --cpu 6 --memory 12288") {
		t.Fatalf("expected tart set with 6 cpus / 12288 MB, calls=%v", f.calls)
	}
	if !strings.Contains(injected, "export GITHUB_TOKEN='tok-dispatch-tart-github'") || !strings.Contains(injected, "export ANTHROPIC_API_KEY='tok-dispatch-tart-claude'") {
		t.Fatalf("unexpected injected env:\n%s", injected)
	}

	infos, err := tt.List(context.Background())
	must(t, err)
	if len(infos) != 1 || infos[0].Name != boxName || !infos[0].Running {
		t.Fatalf("list = %+v", infos)
	}

	must(t, tt.Stop(context.Background(), boxName))
	wipeCall := `tart exec ` + boxName + ` sh -c rm -f "$HOME/dispatch/run/tart-env.sh"`
	wipeIdx := slices.Index(f.calls, wipeCall)
	stopIdx := slices.Index(f.calls, "tart stop "+boxName)
	if wipeIdx < 0 || stopIdx < 0 || wipeIdx >= stopIdx {
		t.Fatalf("expected tart-env.sh wipe before tart stop, calls=%v", f.calls)
	}
	must(t, tt.Remove(context.Background(), boxName))
	if err := tt.Restart(context.Background(), Spec{Name: boxName, RunID: "run-1", Agent: "claude", MustExist: true}); !errors.Is(err, ErrGone) {
		t.Fatalf("MustExist on deleted VM got %v, want ErrGone", err)
	}
}

func TestTartRestartStopsVMWhenWaitReadyFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listed := `[]`
	stoppedWithLiveCtx := false
	f := &tartFakeRunner{
		handle: func(callCtx context.Context, call Call) error {
			args := strings.Join(call.Args, " ")
			switch {
			case args == "list --format json":
				_, _ = io.WriteString(call.Stdout, listed)
			case strings.HasPrefix(args, "clone "):
				listed = `[{"Source":"local","Name":"` + boxName + `","State":"running","Running":true}]`
			case args == "exec "+boxName+" true":
				cancel()
				return errors.New("guest agent not ready")
			case args == "stop "+boxName:
				if callCtx.Err() == nil {
					stoppedWithLiveCtx = true
				}
				listed = `[{"Source":"local","Name":"` + boxName + `","State":"stopped","Running":false}]`
			}
			return nil
		},
	}
	tt := tartWith(f, config.SandboxConfig{Provider: modelProviderTart})
	if err := tt.Restart(ctx, Spec{Name: boxName, RunID: "run-1", Agent: "claude"}); err == nil {
		t.Fatal("expected Restart to fail when waitReady is cancelled")
	}
	if !stoppedWithLiveCtx {
		t.Fatalf("expected Restart to stop leaked VM with uncancelled context, calls=%v", f.calls)
	}
}

func TestTartSetupPlansOnlyWhatIsMissing(t *testing.T) {
	img := builtTartImage("claude", (config.SandboxConfig{}).TartBase())
	built := `[{"Source":"local","Name":"` + img + `","State":"stopped","Running":false}]`
	cases := map[string]struct {
		listed string
		stored bool
		opts   SetupOptions
		want   []string
	}{
		"nothing yet":         {listed: `[]`, want: []string{"image", "github", "claude"}},
		"all is ready":        {listed: built, stored: true, want: []string{}},
		"rebuild":             {listed: built, stored: true, opts: SetupOptions{RebuildImages: true}, want: []string{"image"}},
		"replace credentials": {listed: built, stored: true, opts: SetupOptions{ReplaceCredentials: true}, want: []string{"github", "claude"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tart := listingTart(tc.listed, nil)
			tart.hasSecret = func(context.Context, string) (bool, error) { return tc.stored, nil }
			steps, err := tart.Setup(context.Background(), []string{"claude"}, t.TempDir(), tc.opts)
			must(t, err)
			if got := stepIDs(steps); !slices.Equal(got, tc.want) {
				t.Fatalf("steps %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTartSetupPlansNothingWhenItCannotAsk(t *testing.T) {
	noList := listingTart("", errors.New("no answer"))
	noList.hasSecret = func(context.Context, string) (bool, error) { return true, nil }
	noKeychain := listingTart(`[]`, nil)
	noKeychain.hasSecret = func(context.Context, string) (bool, error) { return false, errors.New("no answer") }
	for name, tart := range map[string]*Tart{"tart list": noList, "keychain": noKeychain} {
		steps, err := tart.Setup(context.Background(), []string{"claude"}, t.TempDir(), SetupOptions{})
		if err == nil || !strings.Contains(err.Error(), "no answer") || len(steps) != 0 {
			t.Fatalf("%s: steps %q, error %v", name, stepIDs(steps), err)
		}
	}
}

func listingTart(listed string, listErr error) *Tart {
	f := &tartFakeRunner{
		handle: func(_ context.Context, call Call) error {
			switch strings.Join(call.Args, " ") {
			case "--version":
				_, _ = io.WriteString(call.Stdout, "2.22.0\n")
			case "list --format json":
				_, _ = io.WriteString(call.Stdout, listed)
				return listErr
			}
			return nil
		},
	}
	return tartWith(f, config.SandboxConfig{Provider: modelProviderTart})
}
