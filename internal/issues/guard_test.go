package issues

import (
	"context"
	"strings"
	"testing"

	"github.com/Kareeme246/dispatch/internal/model"
)

func TestSanitizers(t *testing.T) {
	lines := map[string]string{
		"plain title":                "plain title",
		"\x1b[31mred\x1b[0m":         "red",
		"\x1b]52;c;aGFjaw==\x07clip": "clip",
		"\x1b]0;title\x1b\\after":    "after",
		"tab\tand\nnewline":          "tab and newline",
		"bidi \xe2\x80\xaeevil":      "bidi evil",
		"nul\x00byte":                "nulbyte",
		"\xc2\x9b31mc1":              "c1",
		"  padded  ":                 "padded",
	}
	for in, want := range lines {
		if got := SanitizeLine(in); got != want {
			t.Errorf("SanitizeLine(%q) = %q, want %q", in, got, want)
		}
	}
	if got := SanitizeText("a\r\nb\x1b[2Kc\n\td"); got != "a\nbc\n\td" {
		t.Errorf("SanitizeText kept something unsafe: %q", got)
	}
	if got := SanitizeLine(strings.Repeat("x", 2000)); len(got) > maxLineField+len("…") {
		t.Errorf("expected long lines to be truncated, got %d bytes", len(got))
	}
}

func TestSafeURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://linear.app/acme/issue/ENG-1": "https://linear.app/acme/issue/ENG-1",
		"http://tracker.local/T-1":            "http://tracker.local/T-1",
		"javascript:alert(1)":                 "",
		"file:///etc/passwd":                  "",
		"https://user:pw@evil.example/":       "",
		"https://ok.example/\x1b[2J":          "",
		"//no-scheme.example":                 "",
	} {
		if got := SafeURL(in); got != want {
			t.Errorf("SafeURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIssueIDValidation(t *testing.T) {
	for _, ok := range []string{"42", "#42", "ENG-123", "T-1", "proj.sub_9"} {
		if !model.ValidIssueID(ok) {
			t.Errorf("expected %q to be valid", ok)
		}
	}
	for _, bad := range []string{"", "--web", "-1", "a b", "42;rm -rf", "$(id)", "../etc", strings.Repeat("a", 65), "x\n1"} {
		if model.ValidIssueID(bad) {
			t.Errorf("expected %q to be invalid", bad)
		}
	}
}

func TestGitHubRejectsFlagLikeIssueIDs(t *testing.T) {
	runner := &fakeRunner{lookPath: map[string]string{"gh-axi": "/bin/gh-axi"}}
	gh := NewGitHubProvider(runner)
	project := model.Project{Name: "app", Owner: "acme", Repo: "app"}
	for _, id := range []string{"--web", "-R", "1e3", "0", "007"} {
		if _, err := gh.Get(context.Background(), project, id); err == nil {
			t.Errorf("expected %q to be rejected", id)
		}
	}
	if len(runner.calls) != 0 {
		t.Fatalf("expected no gh-axi calls for invalid IDs, got %v", runner.calls)
	}
	if !gh.MatchesID("#12") || gh.MatchesID("ENG-12") {
		t.Fatal("expected GitHub to match issue numbers only")
	}
}
