package rex

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

type invocation struct {
	dir  string
	name string
	args []string
}

type response struct {
	stdout []byte
	stderr []byte
	err    error
}

type fakeRunner struct {
	calls     []invocation
	responses []response
}

func (f *fakeRunner) Run(_ context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	f.calls = append(f.calls, invocation{
		dir:  dir,
		name: name,
		args: append([]string(nil), args...),
	})
	idx := len(f.calls) - 1
	if idx < len(f.responses) {
		r := f.responses[idx]
		return r.stdout, r.stderr, r.err
	}
	return nil, nil, nil
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	return "/usr/local/bin/" + file, nil
}

func TestWhoAmIAndHosts(t *testing.T) {
	runner := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"session_id":"session:1","window_id":"window:2","block_id":"block:3","host_id":"host-abc","tailscale":{"state":"running","dns_name":"workstation.example.ts.net"}}`)},
			{stdout: []byte(`{"hosts":[{"host":{"id":"host:1","label":"worker1","endpoints":["https://worker1-rex.example.ts.net"]}},{"id":"host:2","label":"studio","endpoints":["https://studio-rex.example.ts.net"]}]}`)},
		},
	}
	client := NewClient(runner)

	who, err := client.WhoAmI(context.Background())
	if err != nil {
		t.Fatalf("WhoAmI error: %v", err)
	}
	if who.SessionID != "session:1" || who.WindowID != "window:2" || who.BlockID != "block:3" || who.HostID != "host-abc" || who.Tailscale.DNSName != "workstation.example.ts.net" {
		t.Fatalf("unexpected WhoAmI: %+v", who)
	}
	if !reflect.DeepEqual(runner.calls[0].args, []string{"whoami", "--json"}) {
		t.Fatalf("unexpected whoami args: %v", runner.calls[0].args)
	}

	hosts, err := client.Hosts(context.Background())
	if err != nil {
		t.Fatalf("Hosts error: %v", err)
	}
	if len(hosts) != 2 || hosts[0].Label != "worker1" || hosts[1].Label != "studio" {
		t.Fatalf("unexpected hosts: %+v", hosts)
	}
	if !reflect.DeepEqual(runner.calls[1].args, []string{"hosts", "--json"}) {
		t.Fatalf("unexpected hosts args: %v", runner.calls[1].args)
	}
}

func TestEnsureProjectSessionReuseAndCreate(t *testing.T) {
	runner := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"sessions":[{"session_id":"session:existing","label":"dispatch-myapp"}]}`)},
		},
	}
	client := NewClient(runner)

	id, err := client.EnsureProjectSession(context.Background(), "", "myapp", "/code/myapp")
	if err != nil {
		t.Fatalf("EnsureProjectSession reuse error: %v", err)
	}
	if id != "session:existing" {
		t.Fatalf("expected session:existing, got %q", id)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected 1 call when reusing session, got %d", len(runner.calls))
	}
	if !reflect.DeepEqual(runner.calls[0].args, []string{"ls", "--json"}) {
		t.Fatalf("unexpected local ls args: %v", runner.calls[0].args)
	}

	runner2 := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"sessions":[{"session_id":"session:other","label":"dispatch-other"}]}`)},
			{stdout: []byte(`{"session_id":"session:new123"}`)},
		},
	}
	client2 := NewClient(runner2)

	id, err = client2.EnsureProjectSession(context.Background(), "worker1", "myapp", "/tmp/dev/myapp")
	if err != nil {
		t.Fatalf("EnsureProjectSession create error: %v", err)
	}
	if id != "session:new123" {
		t.Fatalf("expected session:new123, got %q", id)
	}
	if len(runner2.calls) != 2 {
		t.Fatalf("expected 2 calls when creating session, got %d", len(runner2.calls))
	}
	wantLs := []string{"-S", "worker1", "ls", "--json"}
	if !reflect.DeepEqual(runner2.calls[0].args, wantLs) {
		t.Fatalf("expected %v, got %v", wantLs, runner2.calls[0].args)
	}
	wantNew := []string{"-S", "worker1", "new", "dispatch-myapp", "-c", "/tmp/dev/myapp", "--window", "overview", "--json"}
	if !reflect.DeepEqual(runner2.calls[1].args, wantNew) {
		t.Fatalf("expected %v, got %v", wantNew, runner2.calls[1].args)
	}
}

func TestOpenAgentWindow(t *testing.T) {
	runner := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"window_id":"window:w1","block_ids":["block:b1","block:b2"]}`)},
			{stdout: []byte(`{"window_id":"window:w2","block_ids":["block:b3"]}`)},
		},
	}
	client := NewClient(runner)

	winID, blockID, err := client.OpenAgentWindow(context.Background(), "", "session:s1", "issue-42", "/repo/wt", []string{"claude", "--model", "opus"})
	if err != nil {
		t.Fatalf("OpenAgentWindow local error: %v", err)
	}
	if winID != "window:w1" || blockID != "block:b1" {
		t.Fatalf("unexpected ids: win=%q block=%q", winID, blockID)
	}
	wantLocal := []string{"window", "new", "issue-42", "-s", "session:s1", "-c", "/repo/wt", "--focus=false", "--json", "--", "claude", "--model", "opus"}
	if !reflect.DeepEqual(runner.calls[0].args, wantLocal) {
		t.Fatalf("expected %v, got %v", wantLocal, runner.calls[0].args)
	}

	winID, blockID, err = client.OpenAgentWindow(context.Background(), "worker1", "session:s2", "issue-99", "~/wt", []string{"codex"})
	if err != nil {
		t.Fatalf("OpenAgentWindow remote error: %v", err)
	}
	if winID != "window:w2" || blockID != "block:b3" {
		t.Fatalf("unexpected remote ids: win=%q block=%q", winID, blockID)
	}
	wantRemote := []string{"-S", "worker1", "window", "new", "issue-99", "-s", "session:s2", "-c", "~/wt", "--focus=false", "--json", "--", "codex"}
	if !reflect.DeepEqual(runner.calls[1].args, wantRemote) {
		t.Fatalf("expected %v, got %v", wantRemote, runner.calls[1].args)
	}
}

func TestProgramStatusMappingAndProcessFallback(t *testing.T) {
	cases := []struct {
		state string
		want  model.RunStatus
	}{
		{"working", model.RunWorking},
		{"blocked", model.RunBlocked},
		{"idle", model.RunIdle},
		{"done", model.RunIdle},
		{"error", model.RunBlocked},
		{"something-new", model.RunIdle},
		{"finished", model.RunFinished},
		{"failed", model.RunFailed},
	}

	for _, tc := range cases {
		runner := &fakeRunner{
			responses: []response{
				{stdout: []byte(`{"records":[{"state":"` + tc.state + `","app":"claude","msg":"step 1"}]}`)},
			},
		}
		client := NewClient(runner)
		st, msg, app, err := client.ProgramStatus(context.Background(), "worker1", "block:1")
		if err != nil {
			t.Fatalf("ProgramStatus(%s) error: %v", tc.state, err)
		}
		if st != tc.want || msg != "step 1" || app != "claude" {
			t.Fatalf("state %s: got (%v, %q, %q)", tc.state, st, msg, app)
		}
		wantArgs := []string{"-S", "worker1", "block", "call", "-b", "block:1", "program_status"}
		if !reflect.DeepEqual(runner.calls[0].args, wantArgs) {
			t.Fatalf("expected %v, got %v", wantArgs, runner.calls[0].args)
		}
	}

	doneRunner := &fakeRunner{responses: []response{
		{stdout: []byte(`{"records":[{"state":"done","app":"claude-code","updated_at":"2026-12-14T12:35:04-06:00"}]}`)},
	}}
	st, msg, _, err := NewClient(doneRunner).ProgramStatus(context.Background(), "pro16", "block:9")
	if err != nil || st != model.RunIdle || msg != "done, waiting for you" || len(doneRunner.calls) != 1 {
		t.Fatalf("expected a done agent with its terminal still open to read as idle without a process fallback, got st=%v msg=%q calls=%d err=%v", st, msg, len(doneRunner.calls), err)
	}
	questionRunner := &fakeRunner{responses: []response{
		{stdout: []byte(`{"records":[{"state":"blocked","blocked_on":"question","app":"claude-code"}]}`)},
	}}
	if st, msg, _, _ := NewClient(questionRunner).ProgramStatus(context.Background(), "pro16", "block:9"); st != model.RunBlocked || msg != "waiting for your answer" {
		t.Fatalf("expected a blocked question to explain what the agent waits for, got st=%v msg=%q", st, msg)
	}

	runnerFinished := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"records":[]}`)},
			{stdout: []byte(`{"running":false,"last_exit":0}`)},
		},
	}
	st, _, _, err = NewClient(runnerFinished).ProgramStatus(context.Background(), "", "block:2")
	if err != nil || st != model.RunFinished {
		t.Fatalf("expected RunFinished from process fallback, got st=%v err=%v", st, err)
	}
	wantProc := []string{"block", "call", "-b", "block:2", "process"}
	if !reflect.DeepEqual(runnerFinished.calls[1].args, wantProc) {
		t.Fatalf("expected %v, got %v", wantProc, runnerFinished.calls[1].args)
	}

	runnerFailed := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"records":[]}`)},
			{stdout: []byte(`{"running":false,"last_exit":{"code":2}}`)},
		},
	}
	st, _, _, err = NewClient(runnerFailed).ProgramStatus(context.Background(), "", "block:3")
	if err != nil || st != model.RunFailed {
		t.Fatalf("expected RunFailed for non-zero exit code, got st=%v err=%v", st, err)
	}

	runnerRunning := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"records":[]}`)},
			{stdout: []byte(`{"running":true,"last_exit":null,"foreground":{"name":"agy"}}`)},
		},
	}
	st, _, app, err := NewClient(runnerRunning).ProgramStatus(context.Background(), "", "block:4")
	if err != nil || st != model.RunWorking || app != "agy" {
		t.Fatalf("expected RunWorking with app agy, got st=%v app=%q err=%v", st, app, err)
	}
}

func assertNoWindowMove(t *testing.T, calls []invocation) {
	t.Helper()
	for _, c := range calls {
		for i := 0; i+1 < len(c.args); i++ {
			if c.args[i] == "window" && c.args[i+1] == "move" {
				t.Fatalf("FocusRun must never invoke window move, got %v", c.args)
			}
		}
	}
}

func TestFocusRunAndCloseBlock(t *testing.T) {
	runner := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"session_id":"session:s1","block":{"block_id":"block:b1","window_id":"window:w1"}}`)},
			{stdout: []byte(`{"clients":[{"client_id":"client:cli","info":{"kind":"cli"},"connection_state":"connected"},{"client_id":"client:app","info":{"kind":"app"},"connection_state":"connected"}]}`)},
			{stdout: []byte(`{"clients":[]}`)},
			{stdout: []byte(`{}`)},
			{err: errors.New("secondary focus unsupported")},
			{stdout: []byte(``)},
		},
	}
	client := NewClient(runner)

	res, err := client.FocusRun(context.Background(), FocusTarget{RexHost: "worker1", SessionID: "session:s1", WindowID: "window:w1", BlockID: "block:b1"})
	if err != nil {
		t.Fatalf("FocusRun should succeed when session.select succeeds even if secondary focus fails: %v", err)
	}
	if res.SessionID != "session:s1" || res.WindowID != "window:w1" {
		t.Fatalf("unexpected focus result: %+v", res)
	}
	assertNoWindowMove(t, runner.calls)
	wantInspect := []string{"-S", "worker1", "block", "inspect", "block:b1", "--json"}
	wantClientLs := []string{"-S", "worker1", "client", "ls", "--json"}
	wantLocalLs := []string{"client", "ls", "--json"}
	wantSelect := []string{"-S", "worker1", "-C", "client:app", "do", "session.select", "session_id=session:s1", "window_id=window:w1"}
	wantFocus := []string{"-S", "worker1", "focus", "-s", "session:s1", "block:b1"}
	for i, want := range [][]string{wantInspect, wantClientLs, wantLocalLs, wantSelect, wantFocus} {
		if !reflect.DeepEqual(runner.calls[i].args, want) {
			t.Fatalf("call %d: expected %v, got %v", i, want, runner.calls[i].args)
		}
	}

	if err := client.CloseBlock(context.Background(), "", "block:b1"); err != nil {
		t.Fatalf("CloseBlock error: %v", err)
	}
	wantClose := []string{"block", "close", "block:b1"}
	if !reflect.DeepEqual(runner.calls[5].args, wantClose) {
		t.Fatalf("expected %v, got %v", wantClose, runner.calls[5].args)
	}
}

func TestFocusRunPrefersTheViewersAppOnARemoteHost(t *testing.T) {
	remoteClients := `{"clients":[
		{"client_id":"client:pro16-app","info":{"kind":"app","label":"pro16"},"connection_state":"connected","session_ids":["session:s1"]},
		{"client_id":"client:pro16-conn","connection_state":"connected"},
		{"client_id":"client:mac-app","info":{"kind":"app","label":"macbook24"},"connection_state":"connected","session_ids":["session:s1"]},
		{"client_id":"client:cli","info":{"kind":"cli"},"connection_state":"connected"}]}`
	localClients := `{"clients":[{"client_id":"client:local-app","info":{"kind":"app","label":"macbook24"},"connection_state":"connected"}]}`
	runner := &fakeRunner{responses: []response{
		{stdout: []byte(`{"session_id":"session:s1","block":{"block_id":"block:b1","window_id":"window:w1"}}`)},
		{stdout: []byte(remoteClients)},
		{stdout: []byte(localClients)},
		{stdout: []byte(`null`)},
		{stdout: []byte(``)},
	}}
	if _, err := NewClient(runner).FocusRun(context.Background(), FocusTarget{RexHost: "pro16", SessionID: "session:s1", WindowID: "window:w1", BlockID: "block:b1"}); err != nil {
		t.Fatalf("FocusRun error: %v", err)
	}
	assertNoWindowMove(t, runner.calls)
	wantSelect := []string{"-S", "pro16", "-C", "client:mac-app", "do", "session.select", "session_id=session:s1", "window_id=window:w1"}
	if !reflect.DeepEqual(runner.calls[3].args, wantSelect) {
		t.Fatalf("expected the jump to target the viewer's own app, got %v", runner.calls[3].args)
	}

	refusal := errors.New("exit status 1")
	refusing := &fakeRunner{responses: []response{
		{stdout: []byte(remoteClients)},
		{stdout: []byte(localClients)},
		{err: refusal, stderr: []byte("Error: Rex.app is not accepting actions.")},
		{err: refusal, stderr: []byte("Error: Rex.app is not accepting actions.")},
	}}
	_, err := NewClient(refusing).FocusRun(context.Background(), FocusTarget{RexHost: "pro16", SessionID: "session:s1", ViewerBlock: "block:viewer"})
	if err == nil || !strings.Contains(err.Error(), "Rex.app on this machine, so dispatch cannot jump to the agent on pro16") || strings.Contains(err.Error(), "macbook24") {
		t.Fatalf("expected the error to call the viewer's app 'this machine' and name the agent's host, got %v", err)
	}
	assertNoWindowMove(t, refusing.calls)
}

func TestFocusRunFallsBackWhenAnAppRefusesActions(t *testing.T) {
	clients := `{"clients":[
		{"client_id":"client:a","info":{"kind":"app","label":"pro16"},"connection_state":"connected"},
		{"client_id":"client:b","info":{"kind":"app","label":"studio"},"connection_state":"connected"}]}`
	refusal := errors.New("exit status 1")
	runner := &fakeRunner{responses: []response{
		{stdout: []byte(clients)},
		{stdout: []byte(`{"clients":[]}`)},
		{err: refusal, stderr: []byte("Error: Rex.app is not accepting actions. Turn on Remote Control in its Settings under General.")},
		{stdout: []byte(`null`)},
	}}
	if _, err := NewClient(runner).FocusRun(context.Background(), FocusTarget{RexHost: "pro16", SessionID: "session:s1"}); err != nil {
		t.Fatalf("expected fallback to the next app to succeed, got %v", err)
	}
	if got := runner.calls[3].args; got[3] != "client:b" {
		t.Fatalf("expected retry on client:b, got %v", got)
	}

	allRefuse := &fakeRunner{responses: []response{
		{stdout: []byte(`{"session_id":"session:s1","block":{"block_id":"block:b1","window_id":"window:w1"}}`)},
		{stdout: []byte(clients)},
		{stdout: []byte(`{"clients":[]}`)},
		{err: refusal, stderr: []byte("Error: Rex.app is not accepting actions. Turn on Remote Control in its Settings under General.")},
		{err: refusal, stderr: []byte("Error: Rex.app is not accepting actions. Turn on Remote Control in its Settings under General.")},
		{stdout: []byte(``)},
	}}
	_, err := NewClient(allRefuse).FocusRun(context.Background(), FocusTarget{RexHost: "pro16", SessionID: "session:s1", BlockID: "block:b1", ViewerBlock: "block:viewer"})
	if err == nil || !strings.Contains(err.Error(), "remote control is off in Rex.app on pro16, so dispatch cannot jump to the agent on pro16") {
		t.Fatalf("expected an actionable Remote Control error naming the preferred app, got %v", err)
	}
	if got := allRefuse.calls[5].args; !reflect.DeepEqual(got, []string{"-S", "pro16", "focus", "-s", "session:s1", "block:b1"}) {
		t.Fatalf("expected the agent block focused on the server even when no app accepts, got %v", got)
	}
	assertNoWindowMove(t, allRefuse.calls)

	mixed := &fakeRunner{responses: []response{
		{stdout: []byte(clients)},
		{stdout: []byte(`{"clients":[]}`)},
		{err: refusal, stderr: []byte("Remote Control off")},
		{err: refusal, stderr: []byte("session not found")},
	}}
	_, err = NewClient(mixed).FocusRun(context.Background(), FocusTarget{RexHost: "pro16", SessionID: "session:s1"})
	if err == nil || !strings.Contains(err.Error(), "pro16:") || !strings.Contains(err.Error(), "studio:") {
		t.Fatalf("expected an error naming every app that failed for mixed reasons, got %v", err)
	}
}

func TestFocusRunJumpsInPlaceAndNeverMovesWindows(t *testing.T) {
	refusal := errors.New("exit status 1")
	appRefuses := response{err: refusal, stderr: []byte("Error: Rex.app is not accepting actions. Turn on Remote Control in its Settings under General.")}
	clients := response{stdout: []byte(`{"clients":[{"client_id":"client:app","info":{"kind":"app","label":"macbook24"},"connection_state":"connected"}]}`)}
	viewer := response{stdout: []byte(`{"session_id":"session:viewer","block":{"block_id":"block:viewer","window_id":"window:tui"}}`)}

	otherSession := &fakeRunner{responses: []response{
		{stdout: []byte(`{"session_id":"session:agent","block":{"block_id":"block:b1","window_id":"window:w1"}}`)},
		clients,
		appRefuses,
		{},
		viewer,
	}}
	_, err := NewClient(otherSession).FocusRun(context.Background(), FocusTarget{SessionID: "session:agent", WindowID: "window:stale", BlockID: "block:b1", ViewerBlock: "block:viewer"})
	if err == nil || !strings.Contains(err.Error(), "remote control is off") {
		t.Fatalf("expected actionable Remote Control error when agent is in another session, got %v", err)
	}
	assertNoWindowMove(t, otherSession.calls)
	wantSelect := []string{"-C", "client:app", "do", "session.select", "session_id=session:agent", "window_id=window:w1"}
	if got := otherSession.calls[2].args; !reflect.DeepEqual(got, wantSelect) {
		t.Fatalf("expected %v, got %v", wantSelect, got)
	}

	alreadyHere := &fakeRunner{responses: []response{
		{stdout: []byte(`{"session_id":"session:viewer","block":{"block_id":"block:b1","window_id":"window:w1"}}`)},
		clients,
		appRefuses,
		{},
		viewer,
		{},
		{},
	}}
	res, err := NewClient(alreadyHere).FocusRun(context.Background(), FocusTarget{SessionID: "session:viewer", BlockID: "block:b1", ViewerBlock: "block:viewer"})
	if err != nil {
		t.Fatalf("expected a tab already in the viewer's session to be focused in place, got %v", err)
	}
	if res.SessionID != "session:viewer" || res.WindowID != "window:w1" {
		t.Fatalf("unexpected same-session focus result: %+v", res)
	}
	assertNoWindowMove(t, alreadyHere.calls)
	wantWindowFocus := []string{"window", "focus", "window:w1", "-s", "session:viewer"}
	if got := alreadyHere.calls[5].args; !reflect.DeepEqual(got, wantWindowFocus) {
		t.Fatalf("expected %v, got %v", wantWindowFocus, got)
	}
	wantFocus := []string{"focus", "-s", "session:viewer", "block:b1"}
	if got := alreadyHere.calls[6].args; !reflect.DeepEqual(got, wantFocus) {
		t.Fatalf("expected %v, got %v", wantFocus, got)
	}

	remote := &fakeRunner{responses: []response{
		{stdout: []byte(`{"session_id":"session:agent","block":{"block_id":"block:b1","window_id":"window:w1"}}`)},
		clients,
		{},
		appRefuses,
		{},
	}}
	_, err = NewClient(remote).FocusRun(context.Background(), FocusTarget{RexHost: "pro16", SessionID: "session:agent", BlockID: "block:b1", ViewerBlock: "block:viewer"})
	if err == nil || !strings.Contains(err.Error(), "remote control is off") {
		t.Fatalf("expected the Remote Control error for an agent on another server, got %v", err)
	}
	assertNoWindowMove(t, remote.calls)
}

func TestFocusRunResolvesLiveBlockLocationBeforeJumping(t *testing.T) {
	clients := response{stdout: []byte(`{"clients":[{"client_id":"client:app","info":{"kind":"app","label":"macbook24"},"connection_state":"connected"}]}`)}

	staleSessionAndWindow := &fakeRunner{responses: []response{
		{stdout: []byte(`{"session_id":"session:live","block":{"block_id":"block:b1","window_id":"window:live"}}`)},
		clients,
		{stdout: []byte(`{}`)},
		{stdout: []byte(``)},
	}}
	res, err := NewClient(staleSessionAndWindow).FocusRun(context.Background(), FocusTarget{
		SessionID:   "session:stale",
		WindowID:    "window:stale",
		BlockID:     "block:b1",
		ViewerBlock: "block:viewer",
	})
	if err != nil {
		t.Fatalf("expected jump to live block location to succeed, got %v", err)
	}
	if res.SessionID != "session:live" || res.WindowID != "window:live" {
		t.Fatalf("expected live location returned, got %+v", res)
	}
	assertNoWindowMove(t, staleSessionAndWindow.calls)
	wantSelect := []string{"-C", "client:app", "do", "session.select", "session_id=session:live", "window_id=window:live"}
	if got := staleSessionAndWindow.calls[2].args; !reflect.DeepEqual(got, wantSelect) {
		t.Fatalf("expected %v, got %v", wantSelect, got)
	}
	wantFocus := []string{"focus", "-s", "session:live", "block:b1"}
	if got := staleSessionAndWindow.calls[3].args; !reflect.DeepEqual(got, wantFocus) {
		t.Fatalf("expected %v, got %v", wantFocus, got)
	}

	missingWindow := &fakeRunner{responses: []response{
		{stdout: []byte(`{"session_id":"session:agent","block":{"block_id":"block:b1","window_id":"window:discovered"}}`)},
		clients,
		{stdout: []byte(`{}`)},
		{stdout: []byte(``)},
	}}
	res, err = NewClient(missingWindow).FocusRun(context.Background(), FocusTarget{
		SessionID: "session:agent",
		BlockID:   "block:b1",
	})
	if err != nil || res.SessionID != "session:agent" || res.WindowID != "window:discovered" {
		t.Fatalf("expected discovered window id, got res=%+v err=%v", res, err)
	}
	wantSelectDiscovered := []string{"-C", "client:app", "do", "session.select", "session_id=session:agent", "window_id=window:discovered"}
	if got := missingWindow.calls[2].args; !reflect.DeepEqual(got, wantSelectDiscovered) {
		t.Fatalf("expected %v, got %v", wantSelectDiscovered, got)
	}

	inspectUnsupported := &fakeRunner{responses: []response{
		{stdout: []byte(`{}`)},
		clients,
		{stdout: []byte(`{}`)},
		{stdout: []byte(``)},
	}}
	res, err = NewClient(inspectUnsupported).FocusRun(context.Background(), FocusTarget{
		SessionID: "session:fallback",
		WindowID:  "window:fallback",
		BlockID:   "block:b1",
	})
	if err != nil || res.SessionID != "session:fallback" || res.WindowID != "window:fallback" {
		t.Fatalf("expected fallback to stored ids when inspect lacks session, got res=%+v err=%v", res, err)
	}

	notFound := &fakeRunner{responses: []response{
		{stderr: []byte("Error: block block:gone not found"), err: errors.New("exit status 1")},
	}}
	_, err = NewClient(notFound).FocusRun(context.Background(), FocusTarget{
		SessionID: "session:agent",
		WindowID:  "window:w1",
		BlockID:   "block:gone",
	})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not found error when block no longer exists, got %v", err)
	}
	if len(notFound.calls) != 1 {
		t.Fatalf("expected FocusRun to stop after block not found, got %d calls", len(notFound.calls))
	}
}

type envRecordingRunner struct {
	fakeRunner
	unset [][]string
}

func (r *envRecordingRunner) RunWithoutEnv(ctx context.Context, dir string, unset []string, name string, args ...string) ([]byte, []byte, error) {
	r.unset = append(r.unset, append([]string(nil), unset...))
	return r.Run(ctx, dir, name, args...)
}

func TestRexCommandsIgnoreTheAmbientRexBlock(t *testing.T) {
	runner := &envRecordingRunner{}
	if _, err := NewClient(runner).Capture(context.Background(), "", "block:b1"); err != nil {
		t.Fatalf("Capture error: %v", err)
	}
	if len(runner.unset) != 1 || !reflect.DeepEqual(runner.unset[0], []string{"REX_BLOCK"}) {
		t.Fatalf("expected REX_BLOCK dropped so blocks resolve across sessions, got %v", runner.unset)
	}
}

func TestForwardOpen(t *testing.T) {
	runner := &fakeRunner{
		responses: []response{
			{stdout: []byte("http://127.0.0.1:4387\n")},
			{stdout: []byte("http://127.0.0.1:4388/board\n")},
			{stdout: []byte("http://127.0.0.1:5173\n")},
			{stdout: []byte("http://127.0.0.1:5174\n")},
		},
	}
	client := NewClient(runner)

	out, err := client.ForwardOpen(context.Background(), "", "block:b1", false)
	if err != nil {
		t.Fatalf("ForwardOpen local error: %v", err)
	}
	if out != "http://127.0.0.1:4387" {
		t.Fatalf("expected trimmed url, got %q", out)
	}
	wantLocal := []string{"forward", "open", "block:b1"}
	if !reflect.DeepEqual(runner.calls[0].args, wantLocal) {
		t.Fatalf("expected %v, got %v", wantLocal, runner.calls[0].args)
	}

	out, err = client.ForwardOpen(context.Background(), "local", "4388", true)
	if err != nil {
		t.Fatalf("ForwardOpen local urlOnly error: %v", err)
	}
	if out != "http://127.0.0.1:4388/board" {
		t.Fatalf("unexpected url: %q", out)
	}
	wantLocalURLOnly := []string{"forward", "open", "--url-only", "4388"}
	if !reflect.DeepEqual(runner.calls[1].args, wantLocalURLOnly) {
		t.Fatalf("expected %v, got %v", wantLocalURLOnly, runner.calls[1].args)
	}

	out, err = client.ForwardOpen(context.Background(), "worker1", "http://localhost:5173", false)
	if err != nil {
		t.Fatalf("ForwardOpen remote error: %v", err)
	}
	if out != "http://127.0.0.1:5173" {
		t.Fatalf("unexpected remote url: %q", out)
	}
	wantRemote := []string{"-S", "worker1", "forward", "open", "http://localhost:5173"}
	if !reflect.DeepEqual(runner.calls[2].args, wantRemote) {
		t.Fatalf("expected %v, got %v", wantRemote, runner.calls[2].args)
	}

	out, err = client.ForwardOpen(context.Background(), "worker1", "block:remote1", true)
	if err != nil {
		t.Fatalf("ForwardOpen remote urlOnly error: %v", err)
	}
	if out != "http://127.0.0.1:5174" {
		t.Fatalf("unexpected remote urlOnly: %q", out)
	}
	wantRemoteURLOnly := []string{"-S", "worker1", "forward", "open", "--url-only", "block:remote1"}
	if !reflect.DeepEqual(runner.calls[3].args, wantRemoteURLOnly) {
		t.Fatalf("expected %v, got %v", wantRemoteURLOnly, runner.calls[3].args)
	}

	if _, err := client.ForwardOpen(context.Background(), "worker1", "   ", true); err == nil {
		t.Fatalf("expected error for empty target")
	}
}

func TestBlockExistsAndCapture(t *testing.T) {
	runner := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"block_id":"block:1"}`)},
			{stderr: []byte("Error: block block:2 not found"), err: errors.New("exit status 1")},
			{stderr: []byte("dial tcp 100.64.0.1:443: i/o timeout"), err: errors.New("exit status 1")},
			{stdout: []byte("Board live at http://127.0.0.1:4387/session/abc-123\n")},
		},
	}
	client := NewClient(runner)

	exists, unreachable, err := client.BlockExists(context.Background(), "worker1", "block:1")
	if err != nil || !exists || unreachable {
		t.Fatalf("expected exists=true unreachable=false err=nil, got (%v, %v, %v)", exists, unreachable, err)
	}
	wantInspect1 := []string{"-S", "worker1", "block", "inspect", "block:1", "--json"}
	if !reflect.DeepEqual(runner.calls[0].args, wantInspect1) {
		t.Fatalf("expected %v, got %v", wantInspect1, runner.calls[0].args)
	}

	exists, unreachable, err = client.BlockExists(context.Background(), "", "block:2")
	if err != nil || exists || unreachable {
		t.Fatalf("expected definitive not found (false, false, nil), got (%v, %v, %v)", exists, unreachable, err)
	}

	exists, unreachable, err = client.BlockExists(context.Background(), "worker1", "block:3")
	if err == nil || exists || !unreachable {
		t.Fatalf("expected unreachable (false, true, err), got (%v, %v, %v)", exists, unreachable, err)
	}

	captured, err := client.Capture(context.Background(), "worker1", "block:1")
	if err != nil || captured != "Board live at http://127.0.0.1:4387/session/abc-123\n" {
		t.Fatalf("unexpected capture result: %q err=%v", captured, err)
	}
	wantCap := []string{"-S", "worker1", "capture", "-b", "block:1", "--trim"}
	if !reflect.DeepEqual(runner.calls[3].args, wantCap) {
		t.Fatalf("expected %v, got %v", wantCap, runner.calls[3].args)
	}
}
