package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
	"github.com/Kareeme246/dispatch/internal/sandboxboard"
)

const (
	bridgeRetryBase = 1 * time.Second
	bridgeRetryMax  = 15 * time.Second
)

type sandboxBoardBridge struct {
	cancel context.CancelFunc
}

type sandboxBoardState struct {
	manager *sandboxboard.Manager

	mu      sync.Mutex
	ctx     context.Context
	closed  bool
	bridges map[string]*sandboxBoardBridge
	wg      sync.WaitGroup
}

func newSandboxBoardState(baseDir string) *sandboxBoardState {
	return &sandboxBoardState{
		manager: sandboxboard.NewManager(sandboxboard.Options{
			StateDir: filepath.Join(baseDir, "sandbox-lavish"),
		}),
		bridges: map[string]*sandboxBoardBridge{},
	}
}

func (d *Daemon) setSandboxBoardContext(ctx context.Context) {
	d.boards.mu.Lock()
	d.boards.ctx = ctx
	d.boards.mu.Unlock()
}

func (d *Daemon) sandboxBoardURL(run model.Run) string {
	if !run.Sandboxed() || d.boards == nil {
		return ""
	}
	u := strings.TrimSpace(run.Sandbox.BoardURL)
	if u == "" || !d.boards.manager.IsManagedURL(u) {
		return ""
	}
	return u
}

func (d *Daemon) ensureSandboxBoardBridge(run model.Run) {
	if d.boards == nil || !run.Sandboxed() || !run.Sandbox.Running || !run.Status.IsActive() || run.Sandbox.Name == "" || run.Sandbox.Home == "" || run.ArtifactDir == "" {
		return
	}
	d.boards.mu.Lock()
	if d.boards.closed {
		d.boards.mu.Unlock()
		return
	}
	if _, exists := d.boards.bridges[run.ID]; exists {
		d.boards.mu.Unlock()
		return
	}
	parent := d.boards.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	handle := &sandboxBoardBridge{cancel: cancel}
	d.boards.bridges[run.ID] = handle
	d.boards.wg.Add(1)
	d.boards.mu.Unlock()

	go func(runID string, runCtx context.Context, h *sandboxBoardBridge) {
		defer d.boards.wg.Done()
		defer func() {
			h.cancel()
			d.boards.mu.Lock()
			if d.boards.bridges[runID] == h {
				delete(d.boards.bridges, runID)
			}
			d.boards.mu.Unlock()
		}()
		d.runSandboxBoardBridgeLoop(runCtx, runID)
	}(run.ID, ctx, handle)
}

func (d *Daemon) stopSandboxBoardBridge(runID string) {
	if d.boards == nil {
		return
	}
	d.boards.mu.Lock()
	handle := d.boards.bridges[runID]
	delete(d.boards.bridges, runID)
	d.boards.mu.Unlock()
	if handle != nil {
		handle.cancel()
	}
}

func (d *Daemon) closeSandboxBoards() {
	if d.boards == nil {
		return
	}
	d.boards.mu.Lock()
	d.boards.closed = true
	handles := make([]*sandboxBoardBridge, 0, len(d.boards.bridges))
	for id, handle := range d.boards.bridges {
		handles = append(handles, handle)
		delete(d.boards.bridges, id)
	}
	d.boards.mu.Unlock()
	for _, handle := range handles {
		handle.cancel()
	}
	d.boards.wg.Wait()
	_ = d.boards.manager.Close()
}

func (d *Daemon) runSandboxBoardBridgeLoop(ctx context.Context, runID string) {
	delay := bridgeRetryBase
	for {
		if ctx.Err() != nil {
			return
		}
		run, err := d.store.GetRun(runID)
		if err != nil || !run.Sandboxed() || !run.Sandbox.Running || !run.Status.IsActive() || run.Sandbox.Name == "" || run.Sandbox.Home == "" {
			return
		}
		tool, err := d.runSandboxTool(run)
		if err != nil {
			return
		}
		scriptPath := path.Join(run.Sandbox.Home, boxRunDir, "lavish-bridge.py")
		sockPath := path.Join(run.Sandbox.Home, boxRunDir, "lavish.sock")
		stream, err := tool.Stream(ctx, run.Sandbox.Name, "python3", "-u", scriptPath, sockPath)
		if err != nil {
			if errors.Is(err, sandbox.ErrGone) || ctx.Err() != nil {
				return
			}
			if !waitBridgeRetry(ctx, delay) {
				return
			}
			delay = min(delay*2, bridgeRetryMax)
			continue
		}
		started := time.Now()
		stopStream := context.AfterFunc(ctx, func() { _ = stream.Close() })
		_ = sandboxboard.RunBridge(ctx, stream, sandboxboard.BridgeConfig{
			Manager:     d.boards.manager,
			SandboxHome: run.Sandbox.Home,
			ArtifactDir: run.ArtifactDir,
			SyncArtifacts: func(syncCtx context.Context) error {
				return d.syncSandboxArtifactsForBoard(syncCtx, runID)
			},
			CopyIn: func(copyCtx context.Context, files map[string]sandbox.File) error {
				return d.copyFilesIntoSandbox(copyCtx, runID, files)
			},
			OnBoardURL: func(_ context.Context, boardURL string) {
				d.recordSandboxBoardURL(runID, boardURL)
			},
			OnBoardEnded: func(_ context.Context) {
				d.clearSandboxBoardURL(runID)
			},
			OnBoardChanged: func(_ context.Context) {
				d.TriggerPoll()
			},
		})
		stopStream()
		_ = stream.Close()
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > 10*time.Second {
			delay = bridgeRetryBase
		}
		if !waitBridgeRetry(ctx, delay) {
			return
		}
		delay = min(delay*2, bridgeRetryMax)
	}
}

func waitBridgeRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (d *Daemon) syncSandboxArtifactsForBoard(ctx context.Context, runID string) error {
	run, err := d.store.GetRun(runID)
	if err != nil {
		return err
	}
	b, err := d.boxOf(run)
	if err != nil {
		return err
	}
	return b.locked(ctx, func() error {
		if !b.run.Sandbox.Running {
			return errors.New("sandbox is not running")
		}
		return b.copyBack(ctx)
	})
}

func (d *Daemon) copyFilesIntoSandbox(ctx context.Context, runID string, files map[string]sandbox.File) error {
	packed, err := sandbox.Pack(files)
	if err != nil {
		return err
	}
	run, err := d.store.GetRun(runID)
	if err != nil {
		return err
	}
	b, err := d.boxOf(run)
	if err != nil {
		return err
	}
	return b.locked(ctx, func() error {
		if !b.run.Sandbox.Running {
			return errors.New("sandbox is not running")
		}
		unpackCtx, cancel := context.WithTimeout(ctx, boxCommandLimit)
		defer cancel()
		_, _, err := b.tool.Exec(unpackCtx, b.run.Sandbox.Name, packed, "sh", "-c", `mkdir -p "$HOME/dispatch/run/lavish-inbox" && tar -xf - -C "$HOME"`)
		return err
	})
}

func (d *Daemon) recordSandboxBoardURL(runID, boardURL string) {
	if boardURL == "" {
		return
	}
	d.pollMu.Lock()
	run, err := d.store.GetRun(runID)
	if err != nil || !run.Status.IsActive() || !run.Sandbox.Running {
		d.pollMu.Unlock()
		return
	}
	saved, err := d.store.UpdateSandbox(runID, func(s *model.RunSandbox) { s.BoardURL = boardURL })
	d.pollMu.Unlock()
	if err != nil {
		return
	}
	d.checkLavishBoard(saved, boardURL, d.lavishBoardState(saved, boardURL))
	d.TriggerPoll()
}

func (d *Daemon) clearSandboxBoardURL(runID string) {
	saved, err := d.updateSandbox(runID, func(s *model.RunSandbox) { s.BoardURL = "" })
	if err != nil {
		return
	}
	d.broadcastEvent("run.updated", &saved)
	d.TriggerPoll()
}

func (d *Daemon) openSandboxBoard(ctx context.Context, params ipc.SandboxBoardParams) (ipc.SandboxBoardResult, error) {
	runID := strings.TrimSpace(params.ID)
	requestedFile := strings.TrimSpace(params.File)
	params.File = requestedFile
	run, err := d.store.GetRun(runID)
	if err != nil {
		return ipc.SandboxBoardResult{}, err
	}
	if !run.Sandboxed() {
		return ipc.SandboxBoardResult{}, fmt.Errorf("run %s is not sandboxed", run.ID)
	}
	if run.IsMirror() {
		_, client, cerr := d.serverClient(run.Owner)
		if cerr != nil {
			if requestedFile != "" {
				return ipc.SandboxBoardResult{}, cerr
			}
		} else {
			var remote ipc.SandboxBoardResult
			if _, callErr := client.Call(ctx, "sandbox.open_board", params, &remote); callErr == nil && remote.URL != "" {
				reachable, rerr := d.reachableURL(ctx, run, remote.URL)
				if rerr != nil {
					return ipc.SandboxBoardResult{}, rerr
				}
				return ipc.SandboxBoardResult{URL: reachable}, nil
			} else if requestedFile != "" {
				if callErr != nil {
					return ipc.SandboxBoardResult{}, unanswered(run.Owner, callErr)
				}
				return ipc.SandboxBoardResult{}, fmt.Errorf("run %s did not return a Lavish board URL for %s", run.ID, requestedFile)
			}
		}
		if boardURL := d.runBoardURL(ctx, run); boardURL != "" {
			reachable, rerr := d.reachableURL(ctx, run, boardURL)
			if rerr != nil {
				return ipc.SandboxBoardResult{}, rerr
			}
			return ipc.SandboxBoardResult{URL: reachable}, nil
		}
		return ipc.SandboxBoardResult{}, fmt.Errorf("run %s has no sandbox Lavish board available", run.ID)
	}

	if run.Sandbox.Running && run.Sandbox.Launched {
		_ = d.syncSandboxArtifactsForBoard(ctx, run.ID)
	}
	hostFile, err := resolveSandboxBoardArtifact(run, requestedFile)
	if err != nil {
		return ipc.SandboxBoardResult{}, err
	}
	boardURL, err := d.boards.manager.OpenBoard(ctx, hostFile)
	if err != nil {
		return ipc.SandboxBoardResult{}, err
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level: "info", Component: "lavish", RunID: run.ID, Host: run.AssignedHost, Action: "lavish.sandbox_board_opened",
		Details: map[string]any{"board_url": boardURL, "file": filepath.Base(hostFile)},
	})
	return ipc.SandboxBoardResult{URL: boardURL}, nil
}

func resolveSandboxBoardArtifact(run model.Run, requested string) (string, error) {
	if strings.TrimSpace(run.ArtifactDir) == "" {
		return "", fmt.Errorf("run %s has no artifact directory", run.ID)
	}
	artDir := filepath.Clean(run.ArtifactDir)
	if requested != "" {
		name := filepath.Base(requested)
		if name != requested || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) {
			return "", fmt.Errorf("artifact %q must be a plain filename inside the run artifact directory", requested)
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".html" && ext != ".htm" {
			return "", fmt.Errorf("artifact %q is not an HTML file", name)
		}
		full := filepath.Join(artDir, name)
		info, err := os.Stat(full)
		if err != nil || !info.Mode().IsRegular() {
			return "", fmt.Errorf("HTML artifact %q not found for run %s", name, run.ID)
		}
		return full, nil
	}
	entries, err := os.ReadDir(artDir)
	if err != nil {
		return "", fmt.Errorf("list artifacts for run %s: %w", run.ID, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext == ".html" || ext == ".htm" {
			return filepath.Join(artDir, entry.Name()), nil
		}
	}
	return "", fmt.Errorf("no HTML artifact found for run %s", run.ID)
}
