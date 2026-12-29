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
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/worktree"
)

type Request struct {
	Method   string          `json:"method"`
	MasterID string          `json:"master_id,omitempty"`
	Params   json.RawMessage `json:"params,omitempty"`
}

type Response struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
	Code  string          `json:"code,omitempty"`
	Epoch string          `json:"epoch,omitempty"`
}

type StateSnapshot struct {
	Daemon      model.DaemonStatus  `json:"daemon"`
	Hosts       []model.HostMetrics `json:"hosts"`
	Runs        []model.Run         `json:"runs"`
	ResourceErr string              `json:"resource_err,omitempty"`
}

type Event struct {
	Type     string         `json:"type"`
	Snapshot *StateSnapshot `json:"snapshot,omitempty"`
	Run      *model.Run     `json:"run,omitempty"`
}

type ListRunsParams struct {
	Project string          `json:"project,omitempty"`
	Status  model.RunStatus `json:"status,omitempty"`
}

type RunIDParams struct {
	ID string `json:"id"`
}

type FocusRunParams struct {
	ID          string `json:"id"`
	ViewerBlock string `json:"viewer_block,omitempty"`
}

type FocusRunResult struct {
	SessionID string `json:"session_id,omitempty"`
	WindowID  string `json:"window_id,omitempty"`
}

type ReprioritizeParams struct {
	ID       string         `json:"id"`
	Priority model.Priority `json:"priority"`
}

type CloseRunParams struct {
	ID           string `json:"id"`
	Force        bool   `json:"force,omitempty"`
	SaveProgress bool   `json:"save_progress,omitempty"`
}

type CloseRunResult struct {
	Run         model.Run `json:"run"`
	NeedsForce  bool      `json:"needs_force,omitempty"`
	KeepReason  string    `json:"keep_reason,omitempty"`
	SavedBranch string    `json:"saved_branch,omitempty"`
}

type ReleaseRunParams struct {
	ID    string `json:"id"`
	Force bool   `json:"force,omitempty"`
}

type CleanupRunParams struct {
	ID           string `json:"id"`
	SaveProgress bool   `json:"save_progress,omitempty"`
}

type FinishRunParams struct {
	ID             string `json:"id"`
	Force          bool   `json:"force,omitempty"`
	Message        string `json:"message,omitempty"`
	CallerBlock    string `json:"caller_block,omitempty"`
	SkipBlockClose bool   `json:"-"`
}

type FinishRunResult struct {
	Run        model.Run `json:"run"`
	Closed     bool      `json:"closed"`
	Waiting    bool      `json:"waiting,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	PRNumber   int       `json:"pr_number,omitempty"`
	PRURL      string    `json:"pr_url,omitempty"`
	PRState    string    `json:"pr_state,omitempty"`
	ChecksInfo string    `json:"checks_info,omitempty"`
}

type StartReviewParams struct {
	ID     string `json:"id"`
	Intent string `json:"intent,omitempty"`
	Skip   string `json:"skip,omitempty"`
	Yes    bool   `json:"yes,omitempty"`
}

type StartReviewResult struct {
	Run         model.Run `json:"run"`
	BlockID     string    `json:"block_id"`
	Command     []string  `json:"command,omitempty"`
	AlreadyOpen bool      `json:"already_open,omitempty"`
}

type ResumeAllParams struct {
	InterruptedOnly bool `json:"interrupted_only,omitempty"`
}

type ResumeFailure struct {
	RunID string `json:"run_id"`
	Error string `json:"error"`
}

type ResumeAllResult struct {
	Resumed []model.Run     `json:"resumed"`
	Failed  []ResumeFailure `json:"failed,omitempty"`
}

type PruneParams struct {
	Apply         bool   `json:"apply,omitempty"`
	OlderThan     string `json:"older_than,omitempty"`
	All           bool   `json:"all,omitempty"`
	Project       string `json:"project,omitempty"`
	Host          string `json:"host,omitempty"`
	IncludeParked bool   `json:"include_parked,omitempty"`
	Force         bool   `json:"force,omitempty"`
	SaveProgress  bool   `json:"save_progress,omitempty"`
	PruneOrphans  bool   `json:"prune_orphans,omitempty"`
	SkipPools     bool   `json:"skip_pools,omitempty"`
	SkipLogs      bool   `json:"skip_logs,omitempty"`
	MasterID      string `json:"-"`
}

type PrunedRunItem struct {
	ID               string          `json:"id"`
	Project          string          `json:"project"`
	Status           model.RunStatus `json:"status"`
	Host             string          `json:"host"`
	WorktreePath     string          `json:"worktree_path,omitempty"`
	WorktreeReturned bool            `json:"worktree_returned,omitempty"`
	WorktreeNote     string          `json:"worktree_note,omitempty"`
	SavedBranch      string          `json:"saved_branch,omitempty"`
	LocalBytes       int64           `json:"local_bytes,omitempty"`
}

type PrunedDirItem struct {
	Path    string `json:"path"`
	Project string `json:"project,omitempty"`
	RunID   string `json:"run_id,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
}

type PruneSkippedItem struct {
	ID      string          `json:"id"`
	Project string          `json:"project"`
	Status  model.RunStatus `json:"status"`
	Host    string          `json:"host"`
	Reason  string          `json:"reason"`
}

type PruneLogResult struct {
	Path           string `json:"path,omitempty"`
	BeforeBytes    int64  `json:"before_bytes,omitempty"`
	AfterBytes     int64  `json:"after_bytes,omitempty"`
	ReclaimedBytes int64  `json:"reclaimed_bytes,omitempty"`
	Applied        bool   `json:"applied,omitempty"`
	Error          string `json:"error,omitempty"`
}

type PruneResult struct {
	DryRun         bool                       `json:"dry_run"`
	OlderThan      string                     `json:"older_than"`
	Runs           []PrunedRunItem            `json:"runs"`
	Sandboxes      []string                   `json:"sandboxes,omitempty"`
	OrphanDirs     []PrunedDirItem            `json:"orphan_dirs,omitempty"`
	Skipped        []PruneSkippedItem         `json:"skipped,omitempty"`
	Pools          []worktree.PoolPruneResult `json:"pools,omitempty"`
	DaemonLog      PruneLogResult             `json:"daemon_log,omitempty"`
	ReclaimedBytes int64                      `json:"reclaimed_bytes"`
	Warnings       []string                   `json:"warnings,omitempty"`
}

const (
	runActionTimeout   = 3 * time.Minute
	pruneActionTimeout = 5 * time.Minute
)

var defaultCallTimeout = 30 * time.Second

type Client struct {
	socketPath string
	masterID   string
}

func NewClient(socketPath string) *Client {
	return &Client{socketPath: socketPath}
}

func NewMasterClient(socketPath, masterID string) *Client {
	return &Client{socketPath: socketPath, masterID: masterID}
}

func (c *Client) call(ctx context.Context, method string, params any, out any) error {
	_, err := c.Call(ctx, method, params, out)
	return err
}

func (c *Client) Call(ctx context.Context, method string, params any, out any) (epoch string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return "", fmt.Errorf("connect daemon socket %s: %w", c.socketPath, err)
	}
	defer func() { _ = conn.Close() }()

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	defer close(done)

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(defaultCallTimeout))
	}

	req := Request{Method: method, MasterID: c.masterID}
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return "", fmt.Errorf("marshal params for %s: %w", method, err)
		}
		req.Params = raw
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("marshal request for %s: %w", method, err)
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("write request %s: %w", method, err)
	}

	reader := bufio.NewReader(conn)
	line, err := reader.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("read response %s: %w", method, err)
	}
	line = []byte(strings.TrimSpace(string(line)))
	if len(line) == 0 {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("empty response for %s", method)
	}

	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return "", fmt.Errorf("decode response %s: %w", method, err)
	}
	if !resp.OK {
		if resp.Error == "" {
			resp.Error = fmt.Sprintf("rpc %s failed", method)
		}
		return resp.Epoch, &RemoteError{Message: resp.Error, Code: resp.Code}
	}
	if out != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, out); err != nil {
			return resp.Epoch, fmt.Errorf("decode data for %s: %w", method, err)
		}
	}
	return resp.Epoch, nil
}

type RemoteError struct {
	Message string
	Code    string
}

func ErrorCode(err error) string {
	var remote *RemoteError
	if errors.As(err, &remote) {
		return remote.Code
	}
	return ""
}

func (e *RemoteError) Error() string {
	return e.Message
}

func (c *Client) Ping(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	pingCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	status, err := c.Status(pingCtx)
	return err == nil && status.Running
}

func (c *Client) Status(ctx context.Context) (model.DaemonStatus, error) {
	var out model.DaemonStatus
	err := c.call(ctx, "status", nil, &out)
	return out, err
}

func (c *Client) Snapshot(ctx context.Context) (StateSnapshot, error) {
	var out StateSnapshot
	err := c.call(ctx, "snapshot", nil, &out)
	return out, err
}

func (c *Client) StartRun(ctx context.Context, req model.DispatchRequest) (model.Run, error) {
	var out model.Run
	err := c.call(ctx, "run.start", req, &out)
	return out, err
}

func (c *Client) ListRuns(ctx context.Context, project string, status model.RunStatus) ([]model.Run, error) {
	var out []model.Run
	err := c.call(ctx, "run.list", ListRunsParams{Project: project, Status: status}, &out)
	if out == nil && err == nil {
		out = []model.Run{}
	}
	return out, err
}

func (c *Client) GetRun(ctx context.Context, id string) (model.Run, error) {
	var out model.Run
	err := c.call(ctx, "run.get", RunIDParams{ID: id}, &out)
	return out, err
}

func (c *Client) FocusRun(ctx context.Context, id, viewerBlock string) (FocusRunResult, error) {
	var out FocusRunResult
	err := c.call(ctx, "run.focus", FocusRunParams{ID: id, ViewerBlock: viewerBlock}, &out)
	return out, err
}

func (c *Client) CancelRun(ctx context.Context, id string) (model.Run, error) {
	var out model.Run
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout)
	defer cancel()
	err := c.call(ctx, "run.cancel", RunIDParams{ID: id}, &out)
	return out, err
}

func (c *Client) CleanupRun(ctx context.Context, id string) (model.Run, error) {
	return c.CleanupRunWithOptions(ctx, CleanupRunParams{ID: id})
}

func (c *Client) CleanupRunWithOptions(ctx context.Context, params CleanupRunParams) (model.Run, error) {
	var out model.Run
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout)
	defer cancel()
	err := c.call(ctx, "run.cleanup", params, &out)
	return out, err
}

func withDefaultTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

func (c *Client) ResumeRun(ctx context.Context, id string) (model.Run, error) {
	var out model.Run
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout)
	defer cancel()
	err := c.call(ctx, "run.resume", RunIDParams{ID: id}, &out)
	return out, err
}

func (c *Client) ResumeAllRuns(ctx context.Context, interruptedOnly bool) (ResumeAllResult, error) {
	var out ResumeAllResult
	parked, err := c.ListRuns(ctx, "", model.RunParked)
	if err != nil {
		return out, err
	}
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout*time.Duration(max(1, len(parked))))
	defer cancel()
	err = c.call(ctx, "run.resume_all", ResumeAllParams{InterruptedOnly: interruptedOnly}, &out)
	if out.Resumed == nil && err == nil {
		out.Resumed = []model.Run{}
	}
	return out, err
}

func (c *Client) SuspendRun(ctx context.Context, id string) (model.Run, error) {
	var out model.Run
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout)
	defer cancel()
	err := c.call(ctx, "run.suspend", RunIDParams{ID: id}, &out)
	return out, err
}

func (c *Client) CloseRun(ctx context.Context, id string, force bool) (CloseRunResult, error) {
	return c.CloseRunWithOptions(ctx, CloseRunParams{ID: id, Force: force})
}

func (c *Client) CloseRunWithOptions(ctx context.Context, params CloseRunParams) (CloseRunResult, error) {
	var out CloseRunResult
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout)
	defer cancel()
	err := c.call(ctx, "run.close", params, &out)
	return out, err
}

func (c *Client) ReleaseRun(ctx context.Context, params ReleaseRunParams) (CloseRunResult, error) {
	var out CloseRunResult
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout)
	defer cancel()
	err := c.call(ctx, "run.release", params, &out)
	return out, err
}

func (c *Client) FinishRun(ctx context.Context, params FinishRunParams) (FinishRunResult, error) {
	var out FinishRunResult
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout)
	defer cancel()
	err := c.call(ctx, "run.finish", params, &out)
	return out, err
}

func (c *Client) StartReview(ctx context.Context, params StartReviewParams) (StartReviewResult, error) {
	var out StartReviewResult
	err := c.call(ctx, "run.review", params, &out)
	return out, err
}

func (c *Client) Prune(ctx context.Context, params PruneParams) (PruneResult, error) {
	var out PruneResult
	ctx, cancel := withDefaultTimeout(ctx, pruneActionTimeout)
	defer cancel()
	err := c.call(ctx, "storage.prune", params, &out)
	if out.Runs == nil && err == nil {
		out.Runs = []PrunedRunItem{}
	}
	return out, err
}

func (c *Client) ReprioritizeRun(ctx context.Context, id string, priority model.Priority) (model.Run, error) {
	var out model.Run
	err := c.call(ctx, "queue.reprioritize", ReprioritizeParams{ID: id, Priority: priority}, &out)
	return out, err
}

func (c *Client) Tick(ctx context.Context) error {
	return c.call(ctx, "tick", nil, nil)
}

func (c *Client) Stop(ctx context.Context) error {
	return c.call(ctx, "stop", nil, nil)
}

func (c *Client) Subscribe(ctx context.Context) (<-chan Event, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return nil, fmt.Errorf("connect daemon socket %s: %w", c.socketPath, err)
	}

	payload, err := json.Marshal(Request{Method: "subscribe"})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("send subscribe request: %w", err)
	}

	ch := make(chan Event, 32)
	done := make(chan struct{})

	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	go func() {
		defer close(done)
		defer close(ch)
		defer func() { _ = conn.Close() }()

		reader := bufio.NewReader(conn)
		for {
			line, err := reader.ReadBytes('\n')
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				var ev Event
				if uerr := json.Unmarshal([]byte(trimmed), &ev); uerr == nil {
					select {
					case ch <- ev:
					case <-ctx.Done():
						return
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()

	return ch, nil
}

func (c *Client) EnsureRunning(ctx context.Context, cfg *config.Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg == nil {
		cfg = config.DefaultConfig("")
	}
	if c.Ping(ctx) {
		return nil
	}
	if err := cfg.EnsureDirs(); err != nil {
		return fmt.Errorf("ensure dispatch dirs: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	logPath := filepath.Join(cfg.BaseDir, "daemon.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open daemon log: %w", err)
	}

	cmd := exec.Command(exe, "daemon", "start", "--foreground")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cfg.BaseDir != "" {
		cmd.Env = append(os.Environ(), "DISPATCH_HOME="+cfg.BaseDir)
	}
	startErr := cmd.Start()
	_ = logFile.Close()
	if startErr != nil {
		return fmt.Errorf("start daemon: %w", startErr)
	}
	if cmd.Process != nil {
		go func() {
			_ = cmd.Wait()
		}()
	}

	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		if c.Ping(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("timed out waiting for daemon on %s", c.socketPath)
		case <-ticker.C:
		}
	}
}
