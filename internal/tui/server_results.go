package tui

import (
	"bytes"
	"encoding/json"

	"github.com/Kareeme246/dispatch/internal/tools"
)

type serverTone int

const (
	serverToneDone serverTone = iota
	serverToneWarn
	serverToneErr
)

type serverLine struct {
	text string
	tone serverTone
}

type serverUpdateResult struct {
	Alias   string `json:"alias"`
	Updated bool   `json:"updated"`
	Version string `json:"version"`
	Error   string `json:"error"`
}

type serverReply struct {
	Error    string              `json:"error"`
	Help     []string            `json:"help"`
	Warnings []string            `json:"warnings"`
	Server   *serverUpdateResult `json:"server"`
}

func serverOutcome(run *serverRun, event serverEvent) []serverLine {
	succeeded, problems := serverResults(run, event)
	var lines []serverLine
	if run.stopping && (len(succeeded) == 0 || len(problems) > 0 || event.killed) {
		lines = append(lines, serverLine{run.stoppedText(), serverToneWarn})
	}
	if event.killed {
		lines = append(lines, serverLine{"It did not stop in time and was killed; run it again to finish", serverToneErr})
	}
	lines = append(lines, succeeded...)
	lines = append(lines, problems...)
	if run.skipped != "" {
		lines = append(lines, serverLine{run.skipped, serverToneWarn})
	}
	return lines
}

func serverResults(run *serverRun, event serverEvent) (succeeded, problems []serverLine) {
	stdout := bytes.TrimSpace(event.stdout)
	failed := serverToneErr
	if run.stopping {
		failed = serverToneWarn
	}
	var updates []serverUpdateResult
	if json.Unmarshal(stdout, &updates) == nil && len(updates) > 0 {
		var versions []string
		aliases := map[string][]string{}
		for _, u := range updates {
			switch {
			case u.Error != "":
				problems = append(problems, serverLine{u.Alias + ": " + u.Error, failed})
			case u.Updated:
				if _, seen := aliases[u.Version]; !seen {
					versions = append(versions, u.Version)
				}
				aliases[u.Version] = append(aliases[u.Version], u.Alias)
			}
		}
		for _, version := range versions {
			succeeded = append(succeeded, nowRuns(aliases[version], version))
		}
		return succeeded, problems
	}
	var reply serverReply
	if json.Unmarshal(stdout, &reply) == nil {
		if reply.Server != nil {
			succeeded = append(succeeded, nowRuns([]string{reply.Server.Alias}, reply.Server.Version))
			for _, warning := range reply.Warnings {
				problems = append(problems, serverLine{warning, serverToneWarn})
			}
			return succeeded, problems
		}
		if reply.Error != "" {
			text := reply.Error
			if run.verb == serverVerbSetup && len(reply.Help) > 0 {
				text += "\n" + reply.Help[0]
			}
			return nil, []serverLine{{text, failed}}
		}
	}
	if run.stopping {
		return nil, nil
	}
	reason := lastLine(event.stderr)
	if reason == "" && event.err != nil {
		reason = event.err.Error()
	}
	if reason == "" {
		reason = "it gave no result"
	}
	return nil, []serverLine{{"dispatch server " + run.verb + " failed: " + reason, serverToneErr}}
}

func nowRuns(aliases []string, version string) serverLine {
	verb := " now runs "
	if len(aliases) > 1 {
		verb = " now run "
	}
	return serverLine{joinNames(aliases) + verb + tools.ShortVersion(version), serverToneDone}
}

func (r *serverRun) stoppedText() string {
	switch {
	case r.verb == serverVerbSetup:
		return "Stopped setting up " + r.alias
	case r.alias == "":
		return "Stopped updating the servers"
	default:
		return "Stopped updating " + r.alias
	}
}

func (r *serverRun) busyText() string {
	if r.stopping {
		return "Stopping..."
	}
	if r.verb == serverVerbSetup {
		return "Setting up " + r.alias
	}
	target := r.alias
	if target == "" {
		target = "all servers"
	}
	if r.version == "" {
		return "Updating " + target
	}
	return "Updating " + target + " to " + tools.ShortVersion(r.version)
}
