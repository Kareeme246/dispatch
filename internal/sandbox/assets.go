package sandbox

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/Kareeme246/dispatch/internal/config"
)

const githubProvider = "dispatch-github"

//go:embed assets
var assets embed.FS

var agentProviders = map[string]string{
	"claude": "dispatch-claude",
	"codex":  "dispatch-codex",
	"agy":    "dispatch-gemini",
}

func asset(name string) []byte {
	data, err := assets.ReadFile("assets/" + name)
	if err != nil {
		panic(err)
	}
	return data
}

func knownAgent(agent string) error {
	if !slices.Contains(config.SandboxAgents, agent) {
		return fmt.Errorf("agent %q cannot run in a sandbox", agent)
	}
	return nil
}

func builtImage(agent string) string {
	sum := sha256.New()
	sum.Write(asset("install.sh"))
	sum.Write(asset("Dockerfile"))
	return "dispatch-sandbox-" + agent + ":" + hex.EncodeToString(sum.Sum(nil))[:12]
}

func imageFor(settings config.SandboxConfig, agent string) (image string, own bool) {
	if image = settings.Image[agent]; image != "" {
		return image, true
	}
	return builtImage(agent), false
}

func builtTartImage(agent, base string) string {
	sum := sha256.New()
	sum.Write([]byte(base))
	sum.Write([]byte{0})
	sum.Write(asset("tart-image.sh"))
	return "dispatch-tart-" + agent + "-" + hex.EncodeToString(sum.Sum(nil))[:12]
}

func tartImageFor(settings config.SandboxConfig, agent string) (image string, own bool) {
	if image = settings.Image[agent]; image != "" {
		return image, true
	}
	return builtTartImage(agent, settings.TartBase()), false
}

func writeAssets(dir string, names ...string) error {
	var problems error
	for _, name := range names {
		problems = errors.Join(problems, os.WriteFile(filepath.Join(dir, name), asset(name), 0o600))
	}
	return problems
}
