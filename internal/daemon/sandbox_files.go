package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/sandbox"
	"github.com/Kareeme246/dispatch/internal/sandboxboard"
)

const (
	boxRunDir           = "dispatch/run/"
	boxFirstRunDir      = boxRunDir + "first/"
	maxInstructionBytes = 256 << 10

	prepareBoxScript = `set -eu
root="$HOME/dispatch"
mkdir -p "$root/run/artifacts"
if [ -f "$root/run/tart-env.sh" ]; then
  . "$root/run/tart-env.sh"
fi
if [ -d /usr/local/share/dispatch/home ]; then
  cp -Rn /usr/local/share/dispatch/home/. "$HOME/" || true
fi
git config --global init.defaultBranch main
[ -z "$3" ] || git config --global user.name "$3"
[ -z "$4" ] || git config --global user.email "$4"
if [ -n "${GITHUB_TOKEN:-}" ]; then
  git config --global credential.https://github.com.helper '!f() { [ "$1" = get ] && echo username=x-access-token && echo "password=$GITHUB_TOKEN"; }; f'
fi
if [ ! -d "$root/repo" ]; then
  rm -rf "$root/clone"
  git clone --quiet --filter=blob:none "$1" "$root/clone"
  cd "$root/clone"
  if git show-ref --verify --quiet "refs/remotes/origin/$2"; then
    git checkout --quiet -B "$2" --track "origin/$2"
  elif [ "$5" = pushed ]; then
    echo "the branch $2 was never pushed to GitHub" >&2
    exit 3
  else
    git checkout --quiet --no-track -b "$2"
  fi
  mv "$root/clone" "$root/repo"
fi
printf '%s\n' "$HOME"`

	unpackBoxScript = `set -eu
if [ -f "$HOME/dispatch/run/tart-env.sh" ]; then
  . "$HOME/dispatch/run/tart-env.sh"
fi
rm -rf "$HOME/dispatch/run/first"
tar -xf - -C "$HOME"
if [ -d "$HOME/dispatch/run/first" ]; then
  if [ -f "$HOME/dispatch/run/first/.claude.json" ]; then
    known="$(printf %s "${ANTHROPIC_API_KEY:-}" | tail -c 20 | tr -cd 'A-Za-z0-9:._-')"
    sed "s/@API_KEY@/$known/" "$HOME/dispatch/run/first/.claude.json" >"$HOME/dispatch/run/first/.claude.new"
    mv "$HOME/dispatch/run/first/.claude.new" "$HOME/dispatch/run/first/.claude.json"
  fi
  if [ "${1:-}" = new ]; then
    cp -R "$HOME/dispatch/run/first/." "$HOME/"
  else
    cp -Rn "$HOME/dispatch/run/first/." "$HOME/" || true
  fi
  rm -rf "$HOME/dispatch/run/first"
fi`
)

var agentInstructions = map[string]string{
	"claude": ".claude/CLAUDE.md",
	"codex":  ".codex/AGENTS.md",
	"agy":    ".gemini/GEMINI.md",
}

func cloneURL(project model.Project) (string, error) {
	if err := sandboxRepo(project); err != nil {
		return "", err
	}
	return "https://github.com/" + project.Owner + "/" + project.Repo + ".git", nil
}

func newStartID() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

func boxLaunchScript(startID string, cmd []string) string {
	quoted := make([]string, 0, len(cmd))
	for _, word := range cmd {
		quoted = append(quoted, sandbox.ShellQuote(word))
	}
	return `#!/bin/sh
set -eu
if [ "${1:-}" != ` + startID + ` ] || ! mkdir "$HOME/dispatch/run/start-` + startID + `" 2>/dev/null; then
  echo "dispatch: this start was replaced by a newer one" >&2
  exit 1
fi
cd "$HOME/dispatch/repo"
export PATH="$HOME/dispatch/run/bin:/opt/homebrew/bin:/usr/local/bin:$PATH"
if [ -f "$HOME/dispatch/run/tart-env.sh" ]; then
  . "$HOME/dispatch/run/tart-env.sh"
fi
export DISABLE_AUTOUPDATER=1
if [ -n "${CLAUDE_CODE_OAUTH_TOKEN:-}" ]; then
  unset ANTHROPIC_API_KEY
fi
if [ -n "${OPENAI_API_KEY:-}" ] && command -v codex >/dev/null 2>&1 && [ ! -e "$HOME/.codex/auth.json" ]; then
  printf '%s' "$OPENAI_API_KEY" | codex login --with-api-key >/dev/null
fi
exec ` + strings.Join(quoted, " ") + "\n"
}

const codexWithoutWebSockets = `model_provider = "openai-https"

[model_providers.openai-https]
name = "OpenAI"
base_url = "https://api.openai.com/v1"
wire_api = "responses"
requires_openai_auth = true
supports_websockets = false
`

func firstRunFiles(provider model.SandboxProvider, agent, repo string) (map[string][]byte, error) {
	encode := func(value any) ([]byte, error) { return json.MarshalIndent(value, "", "  ") }
	switch agent {
	case "claude":
		data, err := encode(map[string]any{
			"hasCompletedOnboarding":        true,
			"lastOnboardingVersion":         "2.0.0",
			"theme":                         "dark",
			"bypassPermissionsModeAccepted": true,
			"customApiKeyResponses":         map[string]any{"approved": []string{"@API_KEY@"}},
			"projects":                      map[string]any{repo: map[string]any{"hasTrustDialogAccepted": true}},
		})
		return map[string][]byte{".claude.json": data}, err
	case "codex":
		config := "check_for_update_on_startup = false\n"
		if provider == model.SandboxOpenShell {
			config += codexWithoutWebSockets
		}
		config += fmt.Sprintf("\n[projects.%q]\ntrust_level = \"trusted\"\n", repo)
		return map[string][]byte{".codex/config.toml": []byte(config)}, nil
	case "agy":
		settings, err := encode(map[string]any{"modelProvider": "gemini", "trustedWorkspaces": []string{repo}})
		return map[string][]byte{
			".gemini/antigravity-cli/settings.json":         settings,
			".gemini/antigravity-cli/cache/onboarding.json": []byte(`{"onboardingComplete": true}`),
		}, err
	default:
		return nil, fmt.Errorf("agent %q cannot run in a sandbox", agent)
	}
}

func addFirstRun(files map[string]sandbox.File, provider model.SandboxProvider, agent, home string) error {
	first, err := firstRunFiles(provider, agent, path.Join(home, "dispatch/repo"))
	if err != nil {
		return err
	}
	for name, data := range first {
		files[boxFirstRunDir+name] = sandbox.File{Data: data, Mode: 0o600}
	}
	return nil
}

func (d *Daemon) agentInstructionFile(agent string) ([]byte, error) {
	home, err := d.userHome()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(home, agentInstructions[agent]))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", f.Name())
	}
	data, err := io.ReadAll(io.LimitReader(f, maxInstructionBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxInstructionBytes {
		return nil, fmt.Errorf("%s is larger than %d KB", f.Name(), maxInstructionBytes>>10)
	}
	return data, nil
}

func (d *Daemon) boxFiles(run model.Run, agent, launch string) (map[string]sandbox.File, error) {
	files := map[string]sandbox.File{
		boxRunDir + "launch.sh":                 {Data: []byte(launch), Mode: 0o755},
		boxRunDir + "finish.sh":                 {Data: []byte(finishScriptContent()), Mode: 0o755},
		boxRunDir + "lavish-bridge.py":          {Data: []byte(sandboxboard.BridgeScript), Mode: 0o755},
		boxRunDir + "bin/lavish-axi":            {Data: []byte(sandboxboard.ShimScript), Mode: 0o755},
		boxRunDir + "bin/npx":                   {Data: []byte(sandboxboard.NPXWrapperScript), Mode: 0o755},
		".agents/skills/lavish/SKILL.md":        {Data: []byte(sandboxboard.SandboxLavishSkill), Mode: 0o644},
		".claude/skills/lavish/SKILL.md":        {Data: []byte(sandboxboard.SandboxLavishSkill), Mode: 0o644},
		".codex/skills/lavish/SKILL.md":         {Data: []byte(sandboxboard.SandboxLavishSkill), Mode: 0o644},
		".gemini/config/skills/lavish/SKILL.md": {Data: []byte(sandboxboard.SandboxLavishSkill), Mode: 0o644},
	}
	for _, name := range []string{"system_prompt.md", "task_prompt.md", "prompt.md", resumePromptFileName} {
		data, err := os.ReadFile(filepath.Join(run.RunDir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files[boxRunDir+name] = sandbox.File{Data: data, Mode: 0o644}
	}
	if err := addFirstRun(files, run.Sandbox.Provider, agent, run.Sandbox.Home); err != nil {
		return nil, err
	}
	instructions, err := d.agentInstructionFile(agent)
	if err != nil {
		return nil, fmt.Errorf("read the agent's instruction file: %w", err)
	}
	if len(instructions) > 0 {
		files[agentInstructions[agent]] = sandbox.File{Data: instructions, Mode: 0o644}
	}
	return files, nil
}
