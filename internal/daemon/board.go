package daemon

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/debuglog"
	"github.com/Kareeme246/dispatch/internal/model"
)

var lavishSessionURLPattern = regexp.MustCompile(`https?://[^\s"'<>]+/session/[a-zA-Z0-9_-]+`)

func (d *Daemon) detectLavishBoardURL(ctx context.Context, run model.Run) string {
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

func (d *Daemon) checkLavishBoard(ctx context.Context, run model.Run, boardURL string) {
	if boardURL == "" {
		return
	}
	key := run.ID + "|" + boardURL
	d.pollMu.Lock()
	opened := d.openedBoards[key]
	d.openedBoards[key] = true
	d.pollMu.Unlock()
	if opened {
		return
	}
	var (
		fwdURL   string
		fwdErr   error
		fwdDurMS int64
	)
	remote := isRemoteRexHost(run.RexHost)
	if remote {
		fwdStart := time.Now()
		fwdURL, fwdErr = d.forwardForRun(ctx, run, boardURL, false)
		fwdDurMS = time.Since(fwdStart).Milliseconds()
	}
	lavishLevel := "info"
	lavishErr := ""
	if fwdErr != nil {
		lavishLevel = "warn"
		lavishErr = fwdErr.Error()
	}
	d.logger.LogRun(run.RunDir, debuglog.Entry{
		Level:      lavishLevel,
		Component:  "lavish",
		RunID:      run.ID,
		Host:       run.AssignedHost,
		Action:     "lavish.board_opened",
		DurationMS: fwdDurMS,
		Error:      lavishErr,
		Details: map[string]any{
			"board_url":     boardURL,
			"forwarded_url": fwdURL,
			"rex_host":      run.RexHost,
			"remote":        remote,
		},
	})
	now := d.now()
	run.Status = model.RunBlocked
	run.StatusMsg = "awaiting Lavish review: " + boardURL
	if updated, uerr := d.commitRun(run); uerr == nil {
		run = updated
	}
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
