package daemon

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
)

var lavishSessionURLPattern = regexp.MustCompile(`https?://[^\s"'<>]+/session/[a-zA-Z0-9_-]+`)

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

func (d *Daemon) checkLavishBoard(run model.Run, boardURL string) {
	if boardURL == "" {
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
	fresh.StatusMsg = "awaiting Lavish review: " + boardURL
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
