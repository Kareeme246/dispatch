package harness

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

const piApproveFlag = "--approve"

func decideClaudeTrust(subject trustSubject, files trustFiles) (trustDecision, error) {
	file := files["state"]
	if !file.exists || len(file.content) == 0 {
		return trustDecision{skipped: "claude has not been set up here yet: " + file.path + " is missing"}, nil
	}
	var state struct {
		Projects map[string]struct {
			Trusted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(withoutBOM(file.content), &state); err != nil {
		return trustDecision{}, fmt.Errorf("parse %s: %w", file.path, err)
	}
	if state.Projects[subject.worktree].Trusted || (subject.mainRepo != "" && state.Projects[subject.mainRepo].Trusted) {
		return trustDecision{file: file}, nil
	}
	edit, err := setJSONPath(file.content, []string{"projects", subject.worktree, "hasTrustDialogAccepted"}, "true")
	if err != nil {
		return trustDecision{}, fmt.Errorf("edit %s: %w", file.path, err)
	}
	return trustDecision{file: file, edit: &edit}, nil
}

func decideAgyTrust(subject trustSubject, files trustFiles) (trustDecision, error) {
	file := files["settings"]
	if !file.exists && file.content == nil {
		return trustDecision{skipped: "agy has not been set up here yet: " + filepath.Dir(file.path) + " is missing"}, nil
	}
	quoted, err := quoteJSON(subject.worktree)
	if err != nil {
		return trustDecision{}, err
	}
	if len(file.content) == 0 {
		return trustDecision{file: file, edit: &textEdit{text: "{\n  \"trustedWorkspaces\": [" + quoted + "]\n}\n"}}, nil
	}
	var settings struct {
		Trusted []string `json:"trustedWorkspaces"`
	}
	if err := json.Unmarshal(withoutBOM(file.content), &settings); err != nil {
		return trustDecision{}, fmt.Errorf("parse %s: %w", file.path, err)
	}
	for _, path := range settings.Trusted {
		if path == subject.worktree {
			return trustDecision{file: file}, nil
		}
	}
	edit, err := addToJSONArray(file.content, "trustedWorkspaces", quoted)
	if err != nil {
		return trustDecision{}, fmt.Errorf("edit %s: %w", file.path, err)
	}
	return trustDecision{file: file, edit: &edit}, nil
}

func decideCodexTrust(subject trustSubject, files trustFiles) (trustDecision, error) {
	file := files["config"]
	var cfg struct {
		Projects map[string]struct {
			TrustLevel string `toml:"trust_level"`
		} `toml:"projects"`
	}
	if err := toml.Unmarshal(withoutBOM(file.content), &cfg); err != nil {
		return trustDecision{}, fmt.Errorf("parse %s: %w", file.path, err)
	}
	for _, path := range []string{subject.worktree, subject.mainRepo} {
		switch cfg.Projects[path].TrustLevel {
		case "trusted":
			return trustDecision{}, nil
		case "untrusted":
			return trustDecision{skipped: fmt.Sprintf("%s marks %s as untrusted", file.path, path)}, nil
		}
	}
	quoted, err := quoteJSON(subject.worktree)
	if err != nil {
		return trustDecision{}, err
	}
	return trustDecision{launchArgs: []string{"-c", "projects={" + quoted + "={trust_level=\"trusted\"}}"}}, nil
}

func decidePiTrust(subject trustSubject, files trustFiles) (trustDecision, error) {
	saved := map[string]*bool{}
	if file := files["trust"]; len(file.content) > 0 {
		if err := json.Unmarshal(withoutBOM(file.content), &saved); err != nil {
			return trustDecision{}, fmt.Errorf("parse %s: %w", file.path, err)
		}
	}
	for dir := subject.worktree; ; dir = filepath.Dir(dir) {
		if trusted := saved[dir]; trusted != nil {
			if *trusted {
				return trustDecision{}, nil
			}
			return trustDecision{skipped: fmt.Sprintf("%s marks %s as not trusted", files["trust"].path, dir)}, nil
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	var settings struct {
		Default string `json:"defaultProjectTrust"`
	}
	if file := files["settings"]; len(file.content) > 0 {
		if err := json.Unmarshal(withoutBOM(file.content), &settings); err != nil {
			return trustDecision{}, fmt.Errorf("parse %s: %w", file.path, err)
		}
		if settings.Default == "never" {
			return trustDecision{skipped: file.path + " sets defaultProjectTrust to never"}, nil
		}
	}
	return trustDecision{launchArgs: []string{piApproveFlag}}, nil
}
