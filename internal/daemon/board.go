package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
)

const awaitingLavishReviewPrefix = "awaiting Lavish review: "

var lavishSessionURLPattern = regexp.MustCompile(`https?://[^\s"'<>]+/session/[a-zA-Z0-9_-]+`)

type lavishReviewState int

const (
	lavishStateUnknown lavishReviewState = iota
	lavishStateWaiting
	lavishStateWorking
	lavishStateEnded
)

type lavishStateFile struct {
	Sessions map[string]lavishSession `json:"sessions"`
}

type lavishSession struct {
	Status            string            `json:"status"`
	EndedBy           string            `json:"ended_by"`
	PendingPrompts    int               `json:"pending_prompts"`
	Prompts           []json.RawMessage `json:"prompts"`
	ArtifactFailures  []json.RawMessage `json:"artifact_failures"`
	ClosedDeliverySeq int               `json:"closed_delivery_seq"`
	Chat              []lavishChatEntry `json:"chat"`
}

type lavishChatEntry struct {
	Role         string `json:"role"`
	Receipt      string `json:"receipt"`
	DeliveredAt  string `json:"delivered_at"`
	DeliveredSeq int    `json:"delivered_seq"`
	DoneAt       string `json:"done_at"`
}

type lavishCachedFile struct {
	info     os.FileInfo
	modTime  time.Time
	size     int64
	sessions map[string]lavishReviewState
}

type lavishStateCache struct {
	mu    sync.Mutex
	files map[string]lavishCachedFile
}

func lavishSessionKey(boardURL string) string {
	u, _, _ := strings.Cut(strings.TrimSpace(boardURL), "?")
	u, _, _ = strings.Cut(u, "#")
	const marker = "/session/"
	idx := strings.LastIndex(u, marker)
	if idx < 0 {
		return ""
	}
	key := strings.TrimRight(u[idx+len(marker):], "/")
	if key == "" || strings.Contains(key, "/") {
		return ""
	}
	return key
}

// classifyLavishSession mirrors lavish-axi's session/delivery-receipt model:
// ended -> ended (Send & End or agent end); queued feedback or an open
// delivered user message without done_at -> working; open with no open
// delivery -> waiting on the user.
func classifyLavishSession(s lavishSession) lavishReviewState {
	if s.Status == "ended" {
		return lavishStateEnded
	}
	if s.Status == "feedback" || s.PendingPrompts > 0 || len(s.Prompts) > 0 || len(s.ArtifactFailures) > 0 {
		return lavishStateWorking
	}
	for _, entry := range s.Chat {
		if entry.Role == "user" && entry.Receipt != "none" &&
			entry.DeliveredAt != "" && entry.DoneAt == "" &&
			entry.DeliveredSeq > s.ClosedDeliverySeq {
			return lavishStateWorking
		}
	}
	if s.Status == "open" {
		return lavishStateWaiting
	}
	return lavishStateUnknown
}

func (d *Daemon) lavishStateDir(run model.Run) string {
	if run.Sandboxed() {
		if d.boards == nil || d.boards.manager == nil {
			return ""
		}
		return d.boards.manager.StateDir()
	}
	if env := strings.TrimSpace(os.Getenv("LAVISH_AXI_STATE_DIR")); env != "" {
		return env
	}
	homeFn := d.userHome
	if homeFn == nil {
		homeFn = os.UserHomeDir
	}
	home, err := homeFn()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".lavish-axi")
}

func (d *Daemon) lavishBoardState(run model.Run, boardURL string) lavishReviewState {
	key := lavishSessionKey(boardURL)
	if key == "" {
		return lavishStateUnknown
	}
	stateDir := d.lavishStateDir(run)
	if stateDir == "" {
		return lavishStateUnknown
	}
	statePath := filepath.Join(stateDir, "state.json")
	info, err := os.Stat(statePath)
	if err != nil || !info.Mode().IsRegular() {
		return lavishStateUnknown
	}

	d.lavishCache.mu.Lock()
	if cached, ok := d.lavishCache.files[statePath]; ok &&
		os.SameFile(cached.info, info) &&
		cached.modTime.Equal(info.ModTime()) &&
		cached.size == info.Size() {
		state := cached.sessions[key]
		d.lavishCache.mu.Unlock()
		return state
	}
	d.lavishCache.mu.Unlock()

	raw, err := os.ReadFile(statePath)
	if err != nil {
		return lavishStateUnknown
	}
	var parsed lavishStateFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return lavishStateUnknown
	}
	sessions := make(map[string]lavishReviewState, len(parsed.Sessions))
	for k, s := range parsed.Sessions {
		sessions[k] = classifyLavishSession(s)
	}
	d.lavishCache.mu.Lock()
	if d.lavishCache.files == nil {
		d.lavishCache.files = make(map[string]lavishCachedFile)
	}
	d.lavishCache.files[statePath] = lavishCachedFile{
		info:     info,
		modTime:  info.ModTime(),
		size:     info.Size(),
		sessions: sessions,
	}
	d.lavishCache.mu.Unlock()
	return sessions[key]
}

func isDaemonLavishBlock(run model.Run) bool {
	return run.Status == model.RunBlocked && strings.HasPrefix(run.StatusMsg, awaitingLavishReviewPrefix)
}

func boardStateNotWaiting(state lavishReviewState) bool {
	return state == lavishStateWorking || state == lavishStateEnded
}

func (d *Daemon) detectLavishBoardURL(ctx context.Context, run model.Run) string {
	if run.Sandboxed() {
		return d.sandboxBoardURL(run)
	}
	if strings.TrimSpace(run.ArtifactDir) != "" {
		if raw, err := os.ReadFile(filepath.Join(run.ArtifactDir, "board-url.txt")); err == nil {
			if match := lavishSessionURLPattern.FindString(strings.TrimSpace(string(raw))); match != "" {
				return match
			}
		}
	}
	if strings.TrimSpace(run.RexBlockID) != "" {
		if captured, err := d.rex.Capture(ctx, run.RexHost, run.RexBlockID); err == nil {
			matches := lavishSessionURLPattern.FindAllString(captured, -1)
			if len(matches) > 0 {
				return matches[len(matches)-1]
			}
		}
	}
	return ""
}

func (d *Daemon) runBoardURL(ctx context.Context, run model.Run) string {
	if run.IsMirror() {
		for _, action := range run.Actions {
			if action.Kind == model.ActionOpenBoard {
				return action.URL
			}
		}
		return ""
	}
	if run.Sandboxed() {
		return d.sandboxBoardURL(run)
	}
	if !isLavishDesignRun(run) {
		return ""
	}
	return d.detectLavishBoardURL(ctx, run)
}

func isLavishDesignRun(run model.Run) bool {
	if run.Task != model.TaskDesign && run.Task != model.TaskDesignImplement {
		return false
	}
	hook := strings.TrimSpace(run.DesignHook)
	return hook == "" || hook == "lavish-axi"
}

func isRemoteRexHost(rexHost string) bool {
	h := strings.TrimSpace(rexHost)
	return h != "" && !strings.EqualFold(h, "local")
}

func (d *Daemon) checkLavishBoard(run model.Run, boardURL string, boardState lavishReviewState) {
	if boardURL == "" || boardStateNotWaiting(boardState) || designSummaryReady(run) {
		return
	}
	key := run.ID + "|" + boardURL
	now := d.now()
	d.pollMu.Lock()
	if d.openedBoards[key] {
		d.pollMu.Unlock()
		return
	}
	fresh, err := d.store.GetRun(run.ID)
	if err != nil || !fresh.Status.IsActive() {
		d.pollMu.Unlock()
		return
	}
	fresh.Status = model.RunBlocked
	fresh.StatusMsg = awaitingLavishReviewPrefix + boardURL
	updated, uerr := d.store.UpdateRun(fresh)
	if uerr != nil {
		d.pollMu.Unlock()
		return
	}
	d.openedBoards[key] = true
	d.pollMu.Unlock()
	run = updated
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:     "info",
		Component: "lavish",
		RunID:     run.ID,
		Host:      run.AssignedHost,
		Action:    "lavish.board_opened",
		Details:   map[string]any{"board_url": boardURL, "rex_host": run.RexHost},
	})
	_ = d.store.AppendEvent(run.RunDir, model.RunEvent{
		Timestamp: now,
		RunID:     run.ID,
		Type:      "lavish.board",
		Status:    model.RunBlocked,
		Message:   run.StatusMsg,
		Source:    "daemon",
	})
	_, _ = d.store.SyncRunArtifacts(run)
	d.broadcastEvent("run.updated", &run)
}
