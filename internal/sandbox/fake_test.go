package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

const boxName = "dsp-aaaaaa-bbbbbbbb"

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	c.now = c.now.Add(d)
	return ctx.Err()
}

type fakeTool struct {
	mu      sync.Mutex
	missing []string
	phases  map[string][]string
	calls   []string
	fail    map[string]error
	version string
	status  string
	drivers string
	creds   []string
	noImage bool
	exports map[string]string
	onExec  func(ctx context.Context, call Call) error
}

func newFakeTool() *fakeTool {
	return &fakeTool{
		phases: map[string][]string{}, fail: map[string]error{}, version: "openshell 0.1.12",
		status: "connected", drivers: `[{"name":"docker"}]`, creds: []string{githubProvider, "dispatch-claude"},
	}
}

func (f *fakeTool) LookPath(file string) (string, error) {
	if slices.Contains(f.missing, file) {
		return "", errors.New("not found")
	}
	return "/opt/bin/" + file, nil
}

func (f *fakeTool) Run(ctx context.Context, call Call) error {
	f.mu.Lock()
	line := call.Name + " " + strings.Join(call.Args, " ")
	f.calls = append(f.calls, line)
	for prefix, err := range f.fail {
		if strings.HasPrefix(line, prefix) {
			f.mu.Unlock()
			return err
		}
	}
	out, err := f.answer(call)
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if len(call.Args) > 1 && call.Args[1] == "exec" && f.onExec != nil {
		return f.onExec(ctx, call)
	}
	if call.Stdout != nil {
		_, err = io.WriteString(call.Stdout, out)
	}
	return err
}

func (f *fakeTool) answer(call Call) (string, error) {
	verb := strings.Join(call.Args[:min(2, len(call.Args))], " ")
	switch {
	case call.Name == "docker":
		if f.noImage {
			return "", nil
		}
		return "1a2b3c4d5e6f\n", nil
	case verb == "provider profile":
		exported, ok := f.exports[call.Args[3]]
		if !ok {
			return "", &ExitError{Code: 1, Stderr: "profile not found"}
		}
		return exported, nil
	case verb == "--version":
		return f.version, nil
	case verb == "status -o":
		return fmt.Sprintf(`{"status":%q,"server":"http://127.0.0.1:1"}`, f.status), nil
	case verb == "gateway info":
		return `{"compute_drivers":` + f.drivers + `}`, nil
	case verb == "provider list":
		list := []openShellCredential{}
		for _, name := range f.creds {
			list = append(list, openShellCredential{Name: name, Type: name, Keys: []string{"K"}})
		}
		return page("providers", list), nil
	case verb == "sandbox list":
		list := []openShellSandbox{}
		for name, phases := range f.phases {
			list = append(list, openShellSandbox{Name: name, Phase: phases[0], Created: "2026-12-29 04:30:05"})
			if len(phases) > 1 {
				f.phases[name] = phases[1:]
			}
			if len(phases) > 1 && phases[1] == "" {
				delete(f.phases, name)
			}
		}
		return page("sandboxes", list), nil
	case verb == "sandbox create":
		name := call.Args[3]
		if _, exists := f.phases[name]; exists {
			return "", &ExitError{Code: 1, Stderr: "already exists"}
		}
		f.phases[name] = []string{"Ready"}
		return "", nil
	case verb == "sandbox start":
		f.phases[call.Args[2]] = []string{"Starting", "Ready"}
	case verb == "sandbox stop":
		f.phases[call.Args[2]] = []string{"Stopping", "Stopped"}
	case verb == "sandbox delete":
		f.phases[call.Args[2]] = []string{"Deleting", ""}
	}
	return "", nil
}

func page(field string, items any) string {
	raw, _ := json.Marshal(map[string]any{field: items, "next_page_token": ""})
	return string(raw)
}

func (f *fakeTool) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, line := range f.calls {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

func openShellWith(f *fakeTool) *OpenShell {
	return &OpenShell{
		tool: tool{name: "openshell", runner: f},
		settings: func() (config.SandboxConfig, error) {
			return config.SandboxConfig{Provider: model.SandboxOpenShell}, nil
		},
		clock: &fakeClock{now: time.Unix(1000, 0)},
	}
}

func spec() Spec { return Spec{Name: boxName, RunID: "run-1", Agent: "claude"} }

func mustFail(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got error %v, want one with %q", err, want)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
