package rex

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestInspectBlockStateProcessExitOverridesStaleOSC7501(t *testing.T) {
	runner := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"records":[{"state":"working","app":"claude","msg":"editing","updated_at":"2026-12-23T12:00:00Z"}]}`)},
			{stdout: []byte(`{"last_exit":{"exit_code":-1,"error":"signal: killed"},"child":null,"foreground":null}`)},
		},
	}
	state, err := NewClient(runner).InspectBlockState(context.Background(), "pro16", "block:1")
	if err != nil {
		t.Fatalf("InspectBlockState error: %v", err)
	}
	if !state.ProcessExited || !state.Crashed || state.Status != model.RunFailed {
		t.Fatalf("expected crashed process exit to override stale working OSC 7501, got %+v", state)
	}
	if state.ExitCode == nil || *state.ExitCode != -1 || state.ExitError != "signal: killed" {
		t.Fatalf("expected exit_code=-1 and signal: killed, got %+v", state)
	}
	if !strings.Contains(state.Message, "signal: killed") {
		t.Fatalf("expected crash message to include signal error, got %q", state.Message)
	}
}

func TestInspectBlockStateCleanExitAndBlockedKind(t *testing.T) {
	runnerClean := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"records":[{"state":"working","app":"agy"}]}`)},
			{stdout: []byte(`{"last_exit":{"exit_code":0},"child":null}`)},
		},
	}
	state, err := NewClient(runnerClean).InspectBlockState(context.Background(), "", "block:2")
	if err != nil {
		t.Fatalf("InspectBlockState clean exit error: %v", err)
	}
	if !state.ProcessExited || state.Crashed || state.Status != model.RunFinished || state.ExitCode == nil || *state.ExitCode != 0 {
		t.Fatalf("unexpected clean exit state: %+v", state)
	}

	runnerKind := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"records":[{"state":"blocked","kind":"permission","app":"claude"}]}`)},
			{stdout: []byte(`{"last_exit":null,"child":{"pid":42,"name":"claude"}}`)},
		},
	}
	state, err = NewClient(runnerKind).InspectBlockState(context.Background(), "", "block:3")
	if err != nil {
		t.Fatalf("InspectBlockState kind error: %v", err)
	}
	if state.ProcessExited || state.Status != model.RunBlocked || state.Message != "waiting for permission" {
		t.Fatalf("expected blocked permission from kind field, got %+v", state)
	}
}

func TestBlockProcessAliveDistinguishesDeadBlockFromLiveBlock(t *testing.T) {
	deadRunner := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"session_id":"sess:1","block":{"block_id":"block:dead"}}`)},
			{stdout: []byte(`{"last_exit":{"exit_code":137,"error":"exit status 137"},"child":null}`)},
		},
	}
	alive, exists, unreachable, err := NewClient(deadRunner).BlockProcessAlive(context.Background(), "pro16", "block:dead")
	if err != nil || alive || !exists || unreachable {
		t.Fatalf("expected dead existing block (alive=false, exists=true, unreachable=false), got (%v, %v, %v, %v)", alive, exists, unreachable, err)
	}

	liveRunner := &fakeRunner{
		responses: []response{
			{stdout: []byte(`{"session_id":"sess:1","block":{"block_id":"block:live"}}`)},
			{stdout: []byte(`{"last_exit":null,"child":{"pid":99,"name":"claude"}}`)},
		},
	}
	alive, exists, unreachable, err = NewClient(liveRunner).BlockProcessAlive(context.Background(), "pro16", "block:live")
	if err != nil || !alive || !exists || unreachable {
		t.Fatalf("expected live existing block (alive=true, exists=true), got (%v, %v, %v, %v)", alive, exists, unreachable, err)
	}

	offlineRunner := &fakeRunner{
		responses: []response{
			{stderr: []byte("dial tcp 100.64.0.1:443: i/o timeout"), err: errors.New("exit 1")},
		},
	}
	alive, exists, unreachable, err = NewClient(offlineRunner).BlockProcessAlive(context.Background(), "pro16", "block:off")
	if err == nil || alive || exists || !unreachable {
		t.Fatalf("expected unreachable block, got (%v, %v, %v, %v)", alive, exists, unreachable, err)
	}
}

func TestCaptureTailTrimsAndCaps(t *testing.T) {
	runner := &fakeRunner{
		responses: []response{
			{stdout: []byte("line1\nline2\nline3\nline4\nfatal: oom\n\n\n")},
		},
	}
	full, tail, err := NewClient(runner).CaptureTail(context.Background(), "", "block:1", 2, 100)
	if err != nil {
		t.Fatalf("CaptureTail error: %v", err)
	}
	if !strings.HasPrefix(full, "line1") || strings.HasSuffix(full, "\n") {
		t.Fatalf("expected trimmed full capture, got %q", full)
	}
	if tail != "line4\nfatal: oom" {
		t.Fatalf("expected last 2 lines, got %q", tail)
	}
}

func TestIsConnectivityError(t *testing.T) {
	for _, msg := range []string{
		"dial tcp 100.64.0.1:443: i/o timeout",
		"ssh: connect to host pro16 port 22: Operation timed out",
		"connection reset by peer",
		"no route to host",
	} {
		if !IsConnectivityError(errors.New(msg)) {
			t.Fatalf("expected connectivity error for %q", msg)
		}
	}
	if IsConnectivityError(errors.New("Error: block not found")) {
		t.Fatalf("block not found must not be classified as connectivity error")
	}
	if !IsConnectivityError(context.DeadlineExceeded) {
		t.Fatalf("context.DeadlineExceeded should be classified as connectivity error")
	}
}

func TestFindWindowsByNameParsesRexWindowListAndUnreachable(t *testing.T) {
	rawJSON := `{
  "revision": 9,
  "session_id": "session:s1",
  "label": "dispatch-dispatch",
  "windows": [
    {
      "window_id": "window:w1",
      "label": "off-24-claude",
      "focused_block_id": "block:b1",
      "layers": [{"blocks": [{"block_id": "block:b0", "label": "review"}, {"block_id": "block:b1"}]}]
    },
    {
      "window_id": "window:w2",
      "label": "off-24-claude",
      "layers": [{"blocks": [{"block_id": "block:b2"}]}]
    },
    {
      "window_id": "window:w3",
      "label": "other-win",
      "focused_block_id": "block:b3"
    }
  ]
}`
	runner := &fakeRunner{
		responses: []response{
			{stdout: []byte(rawJSON)},
			{stderr: []byte("dial tcp 100.64.0.2:443: i/o timeout"), err: errors.New("exit 1")},
		},
	}
	c := NewClient(runner)
	matches, err := c.FindWindowsByName(context.Background(), "", "session:s1", "off-24-claude")
	if err != nil {
		t.Fatalf("FindWindowsByName: %v", err)
	}
	if len(matches) != 2 || matches[0].WindowID != "window:w1" || len(matches[0].Blocks) != 2 || matches[0].Blocks[0].Label != "review" || matches[0].Blocks[1].ID != "block:b1" || matches[1].WindowID != "window:w2" || len(matches[1].Blocks) != 1 || matches[1].Blocks[0].ID != "block:b2" {
		t.Fatalf("unexpected matches: %+v", matches)
	}

	if _, err = c.FindWindowsByName(context.Background(), "offline-host", "session:s1", "off-24-claude"); !IsConnectivityError(err) {
		t.Fatalf("expected an unreachable host on timeout, got %v", err)
	}
}

func TestWindowLookupOnlyTrustsDefinitiveAnswers(t *testing.T) {
	for _, tc := range []struct {
		name, stdout, stderr string
		uncertain            bool
	}{
		{name: "missing session", stderr: "Error: session session:s1 not found"},
		{name: "no such session", stderr: "Error: no such session"},
		{name: "empty list", stdout: `{"windows":[]}`},
		{name: "ssh auth", stderr: "pro16: Permission denied (publickey).", uncertain: true},
		{name: "host key", stderr: "Host key verification failed.", uncertain: true},
		{name: "dropped stream", stderr: "unexpected EOF", uncertain: true},
		{name: "missing binary", stderr: "sh: rex: command not found", uncertain: true},
		{name: "unknown failure", stderr: "internal error", uncertain: true},
		{name: "truncated json", stdout: `{"windows":[{"window_id":`, uncertain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := response{stdout: []byte(tc.stdout), stderr: []byte(tc.stderr)}
			if tc.stderr != "" {
				resp.err = errors.New("exit 1")
			}
			c := NewClient(&fakeRunner{responses: []response{resp}})
			matches, err := c.FindWindowsByName(context.Background(), "pro16", "session:s1", "off-24-claude")
			if len(matches) != 0 || (err != nil) != tc.uncertain || IsConnectivityError(err) != tc.uncertain {
				t.Fatalf("uncertain=%v, got matches=%v err=%v", tc.uncertain, matches, err)
			}
		})
	}
}

func TestCaptureTailKeepsWholeCharacters(t *testing.T) {
	for limit := 4; limit <= 9; limit++ {
		runner := &fakeRunner{responses: []response{{stdout: []byte(strings.Repeat("─", 20) + "●")}}}
		_, tail, err := NewClient(runner).CaptureTail(context.Background(), "", "block:1", 5, limit)
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.Repeat("─", limit/3-1) + "●"; !utf8.ValidString(tail) || tail != want {
			t.Fatalf("limit %d: got %q, want %q", limit, tail, want)
		}
	}
}

func TestInspectBlockStateReportsAnUnreadableProcess(t *testing.T) {
	for name, process := range map[string]response{
		"failed call":   {stderr: []byte("boom"), err: errors.New("exit 1")},
		"broken answer": {stdout: []byte("not json")},
		"empty answer":  {},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &fakeRunner{responses: []response{{stdout: []byte(`{"records":[{"state":"done","app":"claude"}]}`)}, process}}
			state, err := NewClient(runner).InspectBlockState(context.Background(), "", "block:1")
			if err != nil || state.Status != model.RunIdle || !state.Reported {
				t.Fatalf("the reported status was lost: %+v, %v", state, err)
			}
			if state.ProcessErr == nil {
				t.Fatal("the unreadable process looks alive")
			}
		})
	}
}
