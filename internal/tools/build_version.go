package tools

import (
	"runtime/debug"
	"strings"
)

func ResolveBuildVersion(version, commit, date string) (string, string, string) {
	info, ok := debug.ReadBuildInfo()
	if !ok || info == nil {
		return version, commit, date
	}
	return resolveBuildVersionFromInfo(version, commit, date, info)
}

func resolveBuildVersionFromInfo(version, commit, date string, info *debug.BuildInfo) (string, string, string) {
	ver := strings.TrimSpace(version)
	com := strings.TrimSpace(commit)
	dt := strings.TrimSpace(date)
	if isPlaceholderVersion(ver) && info.Main.Version != "" && info.Main.Version != "(devel)" {
		ver = info.Main.Version
	}
	var vcsRev, vcsTime string
	var vcsModified bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			vcsRev = strings.TrimSpace(s.Value)
		case "vcs.time":
			vcsTime = strings.TrimSpace(s.Value)
		case "vcs.modified":
			vcsModified = strings.EqualFold(strings.TrimSpace(s.Value), "true")
		}
	}
	if (com == "" || com == "none") && vcsRev != "" {
		if len(vcsRev) > 7 {
			vcsRev = vcsRev[:7]
		}
		if vcsModified {
			vcsRev += "-dirty"
		}
		com = vcsRev
	}
	if (dt == "" || dt == "unknown") && vcsTime != "" {
		dt = vcsTime
	}
	return ver, com, dt
}

func isPlaceholderVersion(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "dev", "0.1.0-dev":
		return true
	default:
		return false
	}
}

func moduleInstallVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info == nil {
		return ""
	}
	return moduleInstallVersionFromInfo(info)
}

func moduleInstallVersionFromInfo(info *debug.BuildInfo) string {
	if strings.TrimSpace(info.Main.Sum) == "" {
		return ""
	}
	return strings.TrimSpace(info.Main.Version)
}
