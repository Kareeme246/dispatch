package main

import (
	"os"

	"github.com/Kareeme246/dispatch/internal/cli"
	"github.com/Kareeme246/dispatch/internal/tools"
	"github.com/Kareeme246/dispatch/internal/tui"
)

var (
	version = "0.1.0-dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	resolvedVersion, resolvedCommit, resolvedDate := tools.ResolveBuildVersion(version, commit, date)
	code := cli.Execute(os.Args[1:], cli.Options{
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
		Version:   resolvedVersion,
		Commit:    resolvedCommit,
		Date:      resolvedDate,
		LaunchTUI: tui.Run,
	})
	os.Exit(code)
}
