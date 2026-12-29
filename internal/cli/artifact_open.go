package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/model"
)

var (
	shownTypes = []string{".md", ".markdown", ".txt", ".log", ".json", ".jsonl", ".csv", ".yaml", ".yml", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".pdf"}
	pageTypes  = []string{".html", ".htm"}
)

func artifactOpener(run model.Run, path string, lavish bool) (opener, why string, err error) {
	ext := strings.ToLower(filepath.Ext(path))
	page := slices.Contains(pageTypes, ext)
	if lavish && run.Sandboxed() {
		return "", "", usageError("--lavish is not available for a run in a sandbox, because the page would run its scripts on this machine",
			fmt.Sprintf("Run 'dispatch artifact ls --run %s' to see the paths", run.ID))
	}
	switch {
	case page && run.Sandboxed():
		return "", "a page from a sandbox is not opened, because it would run its scripts on this machine", nil
	case page && lavish:
		return "lavish-axi", "", nil
	case !page && !slices.Contains(shownTypes, ext):
		return "", "dispatch opens only text, images, PDF and web pages", nil
	case runtime.GOOS == "darwin":
		return "open", "", nil
	default:
		return "xdg-open", "", nil
	}
}

func (a *app) openArtifact(ctx context.Context, run model.Run, path string, lavish bool) error {
	opener, why, err := artifactOpener(run, path, lavish)
	if err != nil {
		return err
	}
	inspect := fmt.Sprintf("Run 'dispatch run inspect %s' to view run metadata", run.ID)
	if opener == "" {
		return a.writeOutput(map[string]any{"run_id": run.ID, "path": path, "opened": false, "reason": why},
			axi.NewDoc().Object("artifact", [][2]any{
				{"run_id", run.ID}, {"path", axi.CollapseHome(path)}, {"opened", false}, {"reason", why},
			}).Help(inspect))
	}
	if _, stderr, err := a.runner.Run(ctx, "", opener, path); err != nil {
		if msg := strings.TrimSpace(string(stderr)); msg != "" {
			err = fmt.Errorf("%s %s failed: %s", opener, path, msg)
		}
		return runtimeError(err, fmt.Sprintf("Run 'dispatch artifact ls --run %s' to view artifact paths", run.ID))
	}
	return a.writeOutput(map[string]any{"run_id": run.ID, "path": path, "opener": opener},
		axi.NewDoc().Object("opened", [][2]any{
			{"run_id", run.ID}, {"path", axi.CollapseHome(path)}, {"opener", opener},
		}).Help(inspect))
}
