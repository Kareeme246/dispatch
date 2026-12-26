package ipc

import (
	"bufio"
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestRunActionsOutlastTheDefaultCallTimeout(t *testing.T) {
	saved := defaultCallTimeout
	defaultCallTimeout = 50 * time.Millisecond
	t.Cleanup(func() { defaultCallTimeout = saved })

	sock := filepath.Join(shortTempDir(t), "daemon.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_, _ = bufio.NewReader(conn).ReadString('\n')
				time.Sleep(200 * time.Millisecond)
				_, _ = conn.Write([]byte(`{"ok":true,"result":{}}` + "\n"))
			}()
		}
	}()

	c, ctx := NewClient(sock), context.Background()
	if _, err := c.Snapshot(ctx); err == nil {
		t.Fatal("expected an ordinary call to use the short default")
	}
	for name, call := range map[string]func() error{
		"resume":  func() error { _, err := c.ResumeRun(ctx, "r"); return err },
		"suspend": func() error { _, err := c.SuspendRun(ctx, "r"); return err },
		"close":   func() error { _, err := c.CloseRun(ctx, "r", true); return err },
		"cancel":  func() error { _, err := c.CancelRun(ctx, "r"); return err },
		"cleanup": func() error { _, err := c.CleanupRun(ctx, "r"); return err },
		"finish":  func() error { _, err := c.FinishRun(ctx, FinishRunParams{ID: "r"}); return err },
	} {
		if err := call(); err != nil {
			t.Errorf("%s gave up on a slow daemon: %v", name, err)
		}
	}
}
