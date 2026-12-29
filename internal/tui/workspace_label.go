package tui

import (
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

func workspaceTitle(run model.Run) string {
	kind := run.WorkspaceKind()
	return strings.ToUpper(kind[:1]) + kind[1:]
}
