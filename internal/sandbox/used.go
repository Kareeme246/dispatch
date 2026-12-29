package sandbox

import (
	"os"
	"path/filepath"

	"github.com/Kareeme246/dispatch/internal/model"
)

const usedDir = "sandboxes"

var Tools = []model.SandboxProvider{model.SandboxDocker, model.SandboxOpenShell, model.SandboxTart}

func NoteUsed(home string, provider model.SandboxProvider) error {
	dir := filepath.Join(home, usedDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, string(provider)), nil, 0o644)
}

func Used(home string) []model.SandboxProvider {
	used := []model.SandboxProvider{}
	for _, provider := range Tools {
		if _, err := os.Stat(filepath.Join(home, usedDir, string(provider))); err == nil {
			used = append(used, provider)
		}
	}
	return used
}
