package axi

import (
	"strings"
	"testing"
)

func TestDocFormatting(t *testing.T) {
	d := NewDoc().
		KV("bin", "~/bin/dispatch").
		KV("description", "Dispatch AI agents").
		Table("projects", []string{"name", "repo"}, [][]string{
			{"dispatch", "acme/dispatch"},
			{"demo", "owner/name, extra"},
		}).
		Help("Run `dispatch --tui` to open TUI")

	out := d.String()
	expected := []string{
		"bin: ~/bin/dispatch",
		"projects[2]{name,repo}:",
		"  dispatch,acme/dispatch",
		`  demo,"owner/name, extra"`,
		"help[1]:",
		"  Run `dispatch --tui` to open TUI",
	}
	for _, want := range expected {
		if !strings.Contains(out, want) {
			t.Fatalf("expected output to contain %q, got:\n%s", want, out)
		}
	}
}

func TestFilterColumns(t *testing.T) {
	cols := []string{"id", "status", "host"}
	rows := [][]string{
		{"r1", "working", "local"},
		{"r2", "queued", "worker1"},
	}
	gotCols, gotRows, err := FilterColumns(cols, rows, "host,id")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(gotCols) != 2 || gotCols[0] != "host" || gotCols[1] != "id" {
		t.Fatalf("unexpected cols: %v", gotCols)
	}
	if gotRows[0][0] != "local" || gotRows[0][1] != "r1" {
		t.Fatalf("unexpected rows: %v", gotRows)
	}
	if _, _, err := FilterColumns(cols, rows, "missing"); err == nil {
		t.Fatal("expected error for unknown field")
	}
}
