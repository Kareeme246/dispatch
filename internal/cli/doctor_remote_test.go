package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDoctorDiscoveredHostUsesMonitorSSHTargetAndFlagsBrokenBinaries(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()

	var sshTarget, remoteScript string
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		switch name {
		case "resource-monitor-axi":
			return []byte(`{"hosts":[{"host":"worker2.local","verdict":"free"}]}`), nil, nil
		case "ssh":
			sshTarget = args[4]
			remoteScript = args[len(args)-1]
			return []byte(strings.Join([]string{
				"tool:rex=/home/dev/.local/bin/rex",
				"tool:treehouse=/home/dev/.local/bin/treehouse",
				"tool:gh=/opt/homebrew/bin/gh",
				"tool:gh-axi=/opt/homebrew/bin/gh-axi",
				"broken-tool:gh-axi=dyld[1]: Library not loaded: /opt/homebrew/opt/llhttp/lib/libllhttp.9.4.dylib",
				"tool:lavish-axi=",
				"tool:no-mistakes=",
				"harness:claude=/home/dev/.local/bin/claude",
				"harness:codex=/opt/homebrew/bin/codex",
				"broken-harness:codex=dyld[2]: Library not loaded",
			}, "\n") + "\n"), nil, nil
		}
		return runner.defaultHandle(dir, name, args)
	}

	code, out, _ := runCLI(t, baseDir, runner, nil, "doctor", "--host", "worker2", "--json")
	if code != 0 {
		t.Fatalf("doctor --host worker2 failed (%d): %s", code, out)
	}
	if sshTarget != "worker2.local" {
		t.Fatalf("expected ssh target from resource monitor (worker2.local), got %q", sshTarget)
	}
	if !strings.Contains(remoteScript, "--help") {
		t.Fatalf("expected startup probe in remote script: %s", remoteScript)
	}

	var rep doctorReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if rep.SSH != "worker2.local" || !rep.OK {
		t.Fatalf("unexpected report: %+v", rep)
	}
	var ghStatus string
	for _, tool := range rep.Tools {
		if tool.Name == "gh-axi" {
			ghStatus = tool.Status
		}
	}
	if ghStatus != "broken" {
		t.Fatalf("expected gh-axi broken, got %q", ghStatus)
	}
	for _, h := range rep.Harnesses {
		if h.Name == "codex" && h.Installed {
			t.Fatalf("broken codex harness should not count as installed")
		}
		if h.Name == "claude" && !h.Installed {
			t.Fatalf("claude harness should be installed")
		}
	}
	joined := strings.Join(rep.Hints, "\n")
	for _, want := range []string{"gh-axi on worker2 is installed at /opt/homebrew/bin/gh-axi but fails to start: dyld[1]", "Harness codex on worker2 is installed but fails to start"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("hints missing %q:\n%s", want, joined)
		}
	}
}
