package cli

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
)

func startSendDaemon(t *testing.T, reply string) (string, chan ipc.RunActionParams) {
	t.Helper()
	baseDir, err := os.MkdirTemp("/tmp", "disp-s-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })
	ln, err := net.Listen("unix", config.DefaultConfig(baseDir).SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	sent := make(chan ipc.RunActionParams, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadBytes('\n')
			var req ipc.Request
			_ = json.Unmarshal(line, &req)
			answer := `{"ok":true,"data":{"running":true}}`
			if req.Method == "run.act" {
				var params ipc.RunActionParams
				_ = json.Unmarshal(req.Params, &params)
				sent <- params
				answer = reply
			}
			_, _ = conn.Write([]byte(answer + "\n"))
			_ = conn.Close()
		}
	}()
	return baseDir, sent
}

const sentReply = `{"ok":true,"data":{"run":{"id":"run-1"},"kind":"send","message":"Sent, and the agent started working"}}`

func TestRunSend(t *testing.T) {
	baseDir, sent := startSendDaemon(t, sentReply)
	for text, args := range map[string][]string{
		"also update the docs": {"run", "send", "run-1", "also update the docs"},
		"- a list":             {"run", "send", "run-1", "--", "- a list"},
	} {
		code, out, errOut := runCLI(t, baseDir, newFakeRunner(), nil, args...)
		if code != 0 || !strings.Contains(out, "started working") {
			t.Fatalf("%v (%d): %s%s", args, code, out, errOut)
		}
		if got := <-sent; got.ID != "run-1" || got.Kind != model.ActionSend || got.Text != text {
			t.Fatalf("sent %+v", got)
		}
	}
}

func useStdin(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "message.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	stdin, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	before := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() { os.Stdin = before; _ = stdin.Close() })
}

func TestRunSendReadsStdin(t *testing.T) {
	baseDir, sent := startSendDaemon(t, sentReply)
	useStdin(t, "- one\r\n- two\n")
	if code, out, errOut := runCLI(t, baseDir, newFakeRunner(), nil, "run", "send", "run-1", "-"); code != 0 {
		t.Fatalf("(%d): %s%s", code, out, errOut)
	}
	if got := <-sent; got.Text != "- one\n- two\n" {
		t.Fatalf("sent %+v", got)
	}
}

func TestRunSendSaysWhenStdinIsTooLong(t *testing.T) {
	baseDir, sent := startSendDaemon(t, sentReply)
	useStdin(t, strings.Repeat("\u0436", 20<<10))
	code, out, errOut := runCLI(t, baseDir, newFakeRunner(), nil, "run", "send", "run-1", "-")
	if code != 2 || !strings.Contains(out+errOut, "over the limit of 16384 bytes. Nothing was sent") {
		t.Fatalf("(%d): %s%s", code, out, errOut)
	}
	if len(sent) != 0 {
		t.Fatalf("sent %+v", <-sent)
	}
}

func TestRunSendRefusesBadInput(t *testing.T) {
	baseDir := t.TempDir()
	for want, args := range map[string][]string{
		"missing required arguments": {"run", "send", "run-1"},
		"the message is empty":       {"run", "send", "run-1", "  "},
		"control character":          {"run", "send", "run-1", "x\x1b[201~"},
		"-- ":                        {"run", "send", "run-1", "- a list"},
	} {
		code, out, errOut := runCLI(t, baseDir, newFakeRunner(), nil, args...)
		if code != 2 || !strings.Contains(out+errOut, want) {
			t.Fatalf("%v (%d), want %q: %s%s", args, code, want, out, errOut)
		}
	}
}

func TestRunSendExplainsAnOlderDaemon(t *testing.T) {
	baseDir, _ := startSendDaemon(t, `{"ok":false,"error":"unknown run action \"send\""}`)
	code, out, errOut := runCLI(t, baseDir, newFakeRunner(), nil, "run", "send", "run-1", "hello")
	if code != 1 || !strings.Contains(out+errOut, "too old to send messages. Nothing was sent") {
		t.Fatalf("(%d): %s%s", code, out, errOut)
	}
}
