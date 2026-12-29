package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/approval"
	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	sandboxCheckTimeout = 3 * time.Minute
	sandboxTestTimeout  = 15 * time.Minute
	shellStartTimeout   = 6 * time.Minute
	shellEndTimeout     = 3 * time.Minute
	maxBlockedShown     = 50
)

func BlockedHosts(run model.Run) []string {
	if !run.Sandboxed() || run.RunDir == "" {
		return nil
	}
	f, err := os.Open(filepath.Join(run.RunDir, SandboxBlocked))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return nil
	}
	hosts := strings.Fields(approval.Sanitize(string(data)))
	return hosts[:min(len(hosts), maxBlockedShown)]
}

type SandboxParams struct {
	Provider model.SandboxProvider `json:"provider,omitempty"`
	Harness  string                `json:"harness,omitempty"`
	Project  string                `json:"project,omitempty"`
}

type SandboxCheck struct {
	Host    string `json:"host"`
	Harness string `json:"harness"`
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
}

type SandboxReport struct {
	Provider model.SandboxProvider `json:"provider"`
	Ready    bool                  `json:"ready"`
	Checks   []SandboxCheck        `json:"checks"`
}

func (r SandboxReport) Problem() string {
	for _, check := range r.Checks {
		if !check.OK {
			problem := check.Host + ": " + check.Message
			if check.Fix != "" {
				problem += "; " + check.Fix
			}
			return problem
		}
	}
	return ""
}

type SandboxTest struct {
	Provider model.SandboxProvider `json:"provider"`
	Harness  string                `json:"harness"`
	Repo     string                `json:"repo"`
	Answer   string                `json:"answer"`
}

type SandboxBoardParams struct {
	ID   string `json:"id"`
	File string `json:"file,omitempty"`
}

type SandboxBoardResult struct {
	URL string `json:"url"`
}

type ShellSession struct {
	Argv []string `json:"argv"`

	conn net.Conn
}

func (c *Client) CheckSandbox(ctx context.Context, params SandboxParams) (SandboxReport, error) {
	var out SandboxReport
	ctx, cancel := withDefaultTimeout(ctx, sandboxCheckTimeout)
	defer cancel()
	err := c.call(ctx, "sandbox.check", params, &out)
	return out, err
}

func (c *Client) TestSandbox(ctx context.Context, params SandboxParams) (SandboxTest, error) {
	var out SandboxTest
	ctx, cancel := withDefaultTimeout(ctx, sandboxTestTimeout)
	defer cancel()
	err := c.call(ctx, "sandbox.test", params, &out)
	return out, err
}

func (c *Client) OpenSandboxBoard(ctx context.Context, params SandboxBoardParams) (SandboxBoardResult, error) {
	var out SandboxBoardResult
	ctx, cancel := withDefaultTimeout(ctx, 45*time.Second)
	defer cancel()
	err := c.call(ctx, "sandbox.open_board", params, &out)
	return out, err
}

func (c *Client) OpenShell(ctx context.Context, runID string) (*ShellSession, error) {
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect daemon socket %s: %w", c.socketPath, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	session, err := openShell(conn, runID)
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return session, nil
}

func openShell(conn net.Conn, runID string) (*ShellSession, error) {
	params, err := json.Marshal(RunIDParams{ID: runID})
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(shellStartTimeout))
	if err := json.NewEncoder(conn).Encode(Request{Method: "run.shell", Params: params}); err != nil {
		return nil, fmt.Errorf("ask the daemon for a shell: %w", err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return nil, fmt.Errorf("the daemon did not open the sandbox: %w", err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, fmt.Errorf("decode the daemon's answer: %w", err)
	}
	if !resp.OK {
		return nil, &RemoteError{Message: resp.Error, Code: resp.Code}
	}
	session := &ShellSession{conn: conn}
	if err := json.Unmarshal(resp.Data, session); err != nil {
		return nil, fmt.Errorf("decode the daemon's answer: %w", err)
	}
	if len(session.Argv) == 0 {
		return nil, errors.New("the daemon named no command for the shell")
	}
	return session, conn.SetDeadline(time.Time{})
}

func (s *ShellSession) Close() error {
	defer func() { _ = s.conn.Close() }()
	half, ok := s.conn.(interface{ CloseWrite() error })
	if !ok || half.CloseWrite() != nil {
		return nil
	}
	_ = s.conn.SetReadDeadline(time.Now().Add(shellEndTimeout))
	answer, err := io.ReadAll(s.conn)
	if err != nil {
		return errors.New("the daemon did not confirm that the sandbox was stopped")
	}
	var resp Response
	if json.Unmarshal(answer, &resp) == nil && resp.Error != "" {
		return errors.New(resp.Error)
	}
	return nil
}
