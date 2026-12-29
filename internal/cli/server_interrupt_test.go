package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/store"
)

type localServer struct {
	t      *testing.T
	home   string
	mu     sync.Mutex
	hosts  []string
	staged []string
	on     func(ctx context.Context, step string)
}

func newLocalServer(t *testing.T) *localServer {
	t.Helper()
	s := &localServer{t: t, home: t.TempDir()}
	s.write(filepath.Join(s.binDir(), "dispatch"), "old")
	return s
}

func (s *localServer) binDir() string { return filepath.Join(s.home, ".local", "bin") }

func (s *localServer) write(path, version string) {
	s.t.Helper()
	script := "#!/bin/sh\n# " + version + "\nprintf '%s\\n' \"$*\" >>\"$HOME/joins\"\n" +
		`printf '{"version":"0.1.0-test","socket":"/tmp/dsp.sock","harnesses":["claude"],"problems":[],"warnings":[]}'` + "\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func (s *localServer) installed() string {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.binDir(), "dispatch"))
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.TrimPrefix(strings.Split(string(data), "\n")[1], "# ")
}

func (s *localServer) stagedLeft() []string {
	s.t.Helper()
	left, err := filepath.Glob(filepath.Join(s.binDir(), ".dispatch.new*"))
	if err != nil {
		s.t.Fatal(err)
	}
	return left
}

func (s *localServer) joins() string {
	data, _ := os.ReadFile(filepath.Join(s.home, "joins"))
	return string(data)
}

func (s *localServer) step(ctx context.Context, name string) {
	if s.on != nil {
		s.on(ctx, name)
	}
}

func (s *localServer) Run(ctx context.Context, _ string, name string, args ...string) ([]byte, []byte, error) {
	if name != "rex" || len(args) < 3 || args[0] != "-S" {
		return newFakeRunner().defaultHandle("", name, args)
	}
	sub := args[2:]
	switch sub[0] {
	case "session":
		return []byte(`{"sessions":[{"label":"dispatch"}]}`), nil, nil
	case "run":
		s.mu.Lock()
		s.hosts = append(s.hosts, args[1])
		s.mu.Unlock()
		argv := sub[slices.Index(sub, "--")+1:]
		switch script := argv[len(argv)-1]; {
		case strings.Contains(script, "mv -f "):
			s.step(ctx, "swap")
		case strings.Contains(script, "--check"):
			s.step(ctx, "check")
		}
		if ctx.Err() != nil {
			return []byte("block:1\n"), nil, ctx.Err()
		}
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Env = []string{"HOME=" + s.home, "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return []byte("block:1\n"), out, err
		}
		return []byte("block:1\n"), nil, nil
	case "cp":
		from, to := sub[len(sub)-2], sub[len(sub)-1]
		if dir, fetch := strings.CutPrefix(from, ":"); fetch {
			return nil, nil, os.CopyFS(filepath.Join(to, filepath.Base(dir)), os.DirFS(dir))
		}
		s.step(ctx, "upload")
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		s.mu.Lock()
		s.staged = append(s.staged, strings.TrimPrefix(to, ":"))
		s.mu.Unlock()
		s.write(strings.TrimPrefix(to, ":"), "new")
	}
	return nil, nil, nil
}

func (s *localServer) LookPath(file string) (string, error) { return "/usr/local/bin/" + file, nil }

func (s *localServer) app(dir string, out *bytes.Buffer) *app {
	s.t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		s.t.Skip("servers are macOS or Linux")
	}
	a := &app{opts: Options{Version: "0.1.0-test"}, baseDir: dir, runner: s, stdout: out, stderr: &bytes.Buffer{}, jsonOut: true}
	if err := a.initRuntime(); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(a.close)
	return a
}

func twoServers(t *testing.T) (string, *config.Config, *store.Store, []config.HostConfig) {
	t.Helper()
	dir, cfg, st := openTestHome(t)
	hosts := []config.HostConfig{
		{Alias: "worker1", Transport: "rex", RexHost: "worker1", Server: true},
		{Alias: "worker2", Transport: "rex", RexHost: "worker2", Server: true},
	}
	if err := cfg.Update(func(c *config.Config) { c.Hosts = hosts }); err != nil {
		t.Fatal(err)
	}
	return dir, cfg, st, hosts
}

func decodeUpdates(t *testing.T, out string) []serverUpdate {
	t.Helper()
	var results []serverUpdate
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return results
}

func updateAndCancelAt(t *testing.T, step string) (*localServer, []serverUpdate) {
	t.Helper()
	dir, _, _, hosts := twoServers(t)
	server := newLocalServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server.on = func(_ context.Context, at string) {
		if at == step {
			cancel()
		}
	}
	var out bytes.Buffer
	err := server.app(dir, &out).updateServers(ctx, hosts)
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 1 || !exit.Silent {
		t.Fatalf("an interrupted update exits 1 after its own output, got %v", err)
	}
	results := decodeUpdates(t, out.String())
	if len(results) != 2 || results[1].Updated || results[1].Error != "not updated: interrupted" || slices.Contains(server.hosts, "worker2") {
		t.Fatalf("no further server may be started: %+v, rex ran on %v", results, server.hosts)
	}
	return server, results
}

func TestAnUpdateCancelledBeforeTheSwapChangesNothing(t *testing.T) {
	for _, step := range []string{"upload", "check"} {
		t.Run(step, func(t *testing.T) {
			server, results := updateAndCancelAt(t, step)
			if got := server.installed(); got != "old" || len(server.stagedLeft()) != 0 {
				t.Fatalf("installed %q, staged %v", got, server.stagedLeft())
			}
			if joins := server.joins(); strings.Contains(joins, "server join") && !strings.Contains(joins, "--check") {
				t.Fatalf("the server must not be restarted:\n%s", joins)
			}
			if results[0].Updated || results[0].Error != "interrupted; dispatch on worker1 was not changed" {
				t.Fatalf("result: %+v", results[0])
			}
		})
	}
}

func TestAnUpdateCancelledDuringTheSwapStillRestartsTheServer(t *testing.T) {
	server, results := updateAndCancelAt(t, "swap")
	if got := server.installed(); got != "new" || len(server.stagedLeft()) != 0 {
		t.Fatalf("installed %q, staged %v", got, server.stagedLeft())
	}
	lines := strings.Split(strings.TrimSpace(server.joins()), "\n")
	if len(lines) != 2 || strings.Contains(lines[1], "--check") {
		t.Fatalf("the restart must run:\n%s", server.joins())
	}
	if !results[0].Updated || results[0].Version != "0.1.0-test" || !strings.HasPrefix(results[0].Error, "interrupted;") {
		t.Fatalf("result: %+v", results[0])
	}
}

func TestEveryUpdateUploadsToItsOwnFile(t *testing.T) {
	dir, _, _, _ := twoServers(t)
	server := newLocalServer(t)
	a := server.app(dir, &bytes.Buffer{})
	for range 2 {
		machine, err := a.reachMachine(context.Background(), "worker1", "worker1")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.installServer(context.Background(), machine, a.step); err != nil {
			t.Fatal(err)
		}
		machine.cleanup(context.Background())
	}
	if len(server.staged) != 2 || server.staged[0] == server.staged[1] {
		t.Fatalf("staged files: %v", server.staged)
	}
}

func TestOnlyOldStagedFilesAreRemoved(t *testing.T) {
	for minutes, want := range map[int][]string{
		staleStagedMinutes: {".dispatch.new", ".dispatch.new-1a2b", "dispatch"},
		0:                  {"dispatch"},
	} {
		dir := t.TempDir()
		old := time.Now().Add(-48 * time.Hour)
		for _, name := range []string{".dispatch.new", ".dispatch.new-1a2b", "dispatch"} {
			file := filepath.Join(dir, name)
			if err := os.WriteFile(file, nil, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(file, old, old); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(1100 * time.Millisecond)
		if out, err := exec.Command("sh", "-c", staleStagedSweep(dir, minutes)).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		left := []string{}
		for _, entry := range entries {
			left = append(left, entry.Name())
		}
		if !slices.Equal(left, want) {
			t.Fatalf("older than %d minutes: left %v, want %v", minutes, left, want)
		}
	}
}

func interruptOnUpload(t *testing.T, server *localServer) {
	t.Helper()
	server.on = func(ctx context.Context, at string) {
		if at != "upload" {
			return
		}
		if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
			t.Error(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Error("SIGINT did not cancel the upload")
		}
	}
}

func TestSIGINTEndsSetupAndUpdateWithReadableOutput(t *testing.T) {
	received := make(chan os.Signal, 2)
	signal.Notify(received, syscall.SIGINT)
	defer signal.Stop(received)

	dir, cfg, st, _ := twoServers(t)
	server := newLocalServer(t)
	startTestDaemon(t, cfg, st, newFakeRunner())
	interruptOnUpload(t, server)

	code, out, errOut := runCLI(t, dir, server, nil, "server", "update", "--all", "--json")
	results := decodeUpdates(t, out)
	if code != 1 || len(results) != 2 || results[0].Error != "interrupted; dispatch on worker1 was not changed" || results[1].Error != "not updated: interrupted" {
		t.Fatalf("update (%d): %s", code, out)
	}
	if !strings.Contains(errOut, "Press Ctrl+C again") {
		t.Fatalf("the user must learn that the interrupt was taken: %s", errOut)
	}

	code, out, _ = runCLI(t, dir, server, nil, "server", "setup", "worker1", "--json")
	var failure struct {
		Error string   `json:"error"`
		Help  []string `json:"help"`
	}
	if err := json.Unmarshal([]byte(out), &failure); err != nil || code != 1 || failure.Error != "interrupted; dispatch on worker1 was not changed" || len(failure.Help) == 0 {
		t.Fatalf("setup (%d): %v %s", code, err, out)
	}
	if got := server.installed(); got != "old" || len(server.stagedLeft()) != 0 {
		t.Fatalf("installed %q, staged %v", got, server.stagedLeft())
	}
}
