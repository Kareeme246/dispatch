package main

import (
	"os"

	"github.com/Kareeme246/dispatch/internal/cli"
	"github.com/Kareeme246/dispatch/internal/tui"
)

var (
	version = "0.1.0-dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	code := cli.Execute(os.Args[1:], cli.Options{
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
		Version:   version,
		Commit:    commit,
		Date:      date,
		LaunchTUI: tui.Run,
	})
	os.Exit(code)
}
