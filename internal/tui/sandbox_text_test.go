package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestTextFromAnAgentCannotControlTheTerminal(t *testing.T) {
	dir := t.TempDir()
	text := "# Plan\n\x1b]52;c;ZXZpbA==\x07\x1b[2Jdo it\x07"
	if err := os.WriteFile(filepath.Join(dir, designSummaryFileName), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := runDesignSummary(model.Run{ArtifactDir: dir}); got != "# Plan\ndo it" {
		t.Fatalf("summary %q", got)
	}
	st := defaultStyles()
	for _, link := range []string{"file:///etc/passwd", "javascript:alert(1)", "vscode://x"} {
		if strings.Contains(renderHyperlink(st, link, "x"), link) || openExternalURLCmd(link) != nil {
			t.Fatalf("%s was linked or opened", link)
		}
	}
	if !strings.Contains(renderHyperlink(st, "https://github.com/acme/app", "x"), "https://github.com/acme/app") {
		t.Fatal("a web link is missing")
	}
}
