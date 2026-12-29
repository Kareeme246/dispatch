package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/tools"
)

func TestToolsLsInstallAndUpdate(t *testing.T) {
	baseDir := t.TempDir()
	runner := newFakeRunner()
	delete(runner.bins, "lavish-axi")
	delete(runner.bins, "no-mistakes")

	code, out, _ := runCLI(t, baseDir, runner, nil, "tools", "ls")
	if code != 0 {
		t.Fatalf("tools ls failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"tools[6]{name,role,required,installed,can_install,can_update,path}:",
		"rex,both,true,true,false,false,/usr/local/bin/rex",
		"treehouse,both,true,true,true,true,/usr/local/bin/treehouse",
		"gh-axi,both,true,true,true,true,/usr/local/bin/gh-axi",
		"lavish-axi,both,false,false,true,true,",
		"help[",
		"dispatch tools install --all",
		"dispatch tools update --all",
		"dispatch update --check",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tools ls output missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "ls", "--fields", "name,installed")
	if code != 0 {
		t.Fatalf("tools ls --fields failed (%d): %s", code, out)
	}
	if !strings.Contains(out, "tools[6]{name,installed}:") || !strings.Contains(out, "  gh-axi,true\n") || !strings.Contains(out, "  lavish-axi,false\n") {
		t.Errorf("unexpected tools ls --fields output:\n%s", out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "ls", "--json")
	if code != 0 {
		t.Fatalf("tools ls --json failed (%d): %s", code, out)
	}
	var listed []tools.ToolStatus
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		t.Fatalf("unmarshal tools ls json: %v\nout=%s", err, out)
	}
	if len(listed) != 6 || listed[0].Name != "rex" || !listed[0].Installed {
		t.Fatalf("unexpected tools ls json: %+v", listed)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "install")
	if code != 2 || !strings.Contains(out, "error:") || !strings.Contains(out, "help[") {
		t.Fatalf("expected exit 2 with AXI error for bare tools install, got %d; out=%s", code, out)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "install", "gh-axi", "--all")
	if code != 2 || !strings.Contains(out, "error:") {
		t.Fatalf("expected exit 2 combining name and --all, got %d; out=%s", code, out)
	}

	var cmds []string
	runner.handlers = func(dir, name string, args []string) ([]byte, []byte, error) {
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		switch name {
		case "npm":
			return []byte("added 1 package\n"), nil, nil
		case "treehouse":
			return []byte("treehouse updated\n"), nil, nil
		case "gh-axi":
			return []byte("gh-axi updated\n"), nil, nil
		case "resource-monitor-axi":
			return []byte("resource-monitor-axi updated\n"), nil, nil
		case "go":
			return []byte("installed no-mistakes\n"), nil, nil
		}
		return runner.defaultHandle(dir, name, args)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "install", "gh-axi")
	if code != 0 {
		t.Fatalf("tools install gh-axi failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"ok: true",
		"results[1]{name,action,ok,command,output,error}:",
		"gh-axi,install,true,npm install -g gh-axi,added 1 package,",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tools install gh-axi missing %q\nfull output:\n%s", want, out)
		}
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "install", "unknown-tool")
	if code != 1 {
		t.Fatalf("expected exit 1 for unknown tool install, got %d; out=%s", code, out)
	}
	if !strings.Contains(out, "ok: false") || !strings.Contains(out, "unknown-tool,install,false") || !strings.Contains(out, "help[") {
		t.Errorf("unexpected unknown tool install output:\n%s", out)
	}

	cmds = nil
	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "install", "--all")
	if code != 0 {
		t.Fatalf("tools install --all failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"ok: true",
		"results[2]{name,action,ok,command,output,error}:",
		"lavish-axi,install,true,npm install -g lavish-axi,added 1 package,",
		"no-mistakes,install,true,go install github.com/kunchenguid/no-mistakes/cmd/no-mistakes@latest,installed no-mistakes,",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tools install --all missing %q\nfull output:\n%s", want, out)
		}
	}
	if len(cmds) != 2 {
		t.Fatalf("expected 2 install commands, got %d: %v", len(cmds), cmds)
	}

	cmds = nil
	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "update", "--all")
	if code != 0 {
		t.Fatalf("tools update --all failed (%d): %s", code, out)
	}
	for _, want := range []string{
		"ok: true",
		"results[3]{name,action,ok,command,output,error}:",
		"treehouse,update,true,treehouse update,treehouse updated,",
		"gh-axi,update,true,gh-axi update,gh-axi updated,",
		"resource-monitor-axi,update,true,resource-monitor-axi update,resource-monitor-axi updated,",
		"help[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tools update --all missing %q\nfull output:\n%s", want, out)
		}
	}
	if len(cmds) != 3 {
		t.Fatalf("expected 3 update commands, got %d: %v", len(cmds), cmds)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "update", "--all", "--json")
	if code != 0 {
		t.Fatalf("tools update --all --json failed (%d): %s", code, out)
	}
	var updateResults []tools.ActionResult
	if err := json.Unmarshal([]byte(out), &updateResults); err != nil {
		t.Fatalf("unmarshal tools update json: %v\nout=%s", err, out)
	}
	if len(updateResults) != 3 || !updateResults[0].OK {
		t.Fatalf("unexpected tools update json: %+v", updateResults)
	}

	code, out, _ = runCLI(t, baseDir, runner, nil, "tools", "update")
	if code != 2 || !strings.Contains(out, "error:") {
		t.Fatalf("expected exit 2 for bare tools update, got %d; out=%s", code, out)
	}
}
