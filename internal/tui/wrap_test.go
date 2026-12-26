package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

func TestWrapTextWideCharactersUseDisplayCells(t *testing.T) {
	lines := wrapText("界界界", 4)
	if got := strings.Join(lines, ""); got != "界界界" {
		t.Fatalf("wide chars lost: %q from %q", got, lines)
	}
	if len(lines) != 2 || lipgloss.Width(lines[0]) > 4 || lipgloss.Width(lines[1]) > 4 {
		t.Fatalf("expected display-width wrap <= 4, got %q widths %v", lines, []int{lipgloss.Width(lines[0]), lipgloss.Width(lines[1])})
	}
}

func TestWrapTextDisplayWidthAndPreservedTextAcrossWidths(t *testing.T) {
	samples := []string{
		"界界界",
		"😀😀😀",
		"alpha 界界 beta 😀 gamma",
		"mixed界界😀😀words and more 界",
	}
	for _, sample := range samples {
		wantCompact := strings.Join(strings.Fields(sample), "")
		for width := 1; width <= 20; width++ {
			lines := wrapText(sample, width)
			if got := strings.Join(strings.Fields(strings.Join(lines, " ")), ""); got != wantCompact {
				t.Fatalf("width %d: text not preserved:\n got %q\nwant %q\nlines %q", width, got, wantCompact, lines)
			}
			if !strings.ContainsAny(sample, " \t") && strings.Join(lines, "") != sample {
				t.Fatalf("width %d: unwrapped tokens not preserved exactly: %q", width, lines)
			}
			for _, line := range lines {
				lw := lipgloss.Width(line)
				if lw > width {
					if width == 1 && lw <= 2 {
						continue
					}
					t.Fatalf("width %d: line %q display width %d exceeds budget (all lines %q)", width, line, lw, lines)
				}
			}
		}
	}
}

func TestWrapTextEmptyAndNewlines(t *testing.T) {
	if got := wrapText("", 10); len(got) != 1 || got[0] != "" {
		t.Fatalf("empty wrap = %q", got)
	}
	got := wrapText("one\n\ntwo three", 5)
	if strings.Join(got, "|") != "one||two|three" {
		t.Fatalf("unexpected multiline wrap: %q", got)
	}
}

func TestWrapAndTruncatePreserveGraphemeClusters(t *testing.T) {
	cases := []struct {
		name     string
		cluster  string
		repeat   int
		maxWidth int
	}{
		{name: "skin-tone-emoji", cluster: "👩🏽", repeat: 3, maxWidth: 2},
		{name: "zwj-family", cluster: "👨‍👩‍👧‍👦", repeat: 3, maxWidth: 4},
		{name: "regional-flag", cluster: "🇺🇸", repeat: 3, maxWidth: 2},
		{name: "combining-accent", cluster: "e\u0301", repeat: 4, maxWidth: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := strings.Repeat(tc.cluster, tc.repeat)
			for width := 1; width <= 10; width++ {
				lines := wrapText(input, width)
				if got := strings.Join(lines, ""); got != input {
					t.Fatalf("width %d: text not preserved: got %q want %q", width, got, input)
				}
				for _, line := range lines {
					if strings.ReplaceAll(line, tc.cluster, "") != "" {
						t.Fatalf("width %d: grapheme cluster %q split across line %q (all %q)", width, tc.cluster, line, lines)
					}
					lw := lipgloss.Width(line)
					cw := lipgloss.Width(tc.cluster)
					if lw > width && lw > cw {
						t.Fatalf("width %d: line %q width %d exceeds budget", width, line, lw)
					}
				}
			}
			cw := lipgloss.Width(tc.cluster)
			trunc := truncateText(input, cw+1)
			if trunc != tc.cluster+"…" {
				t.Fatalf("truncateText(%q, %d) = %q, want %q", input, cw+1, trunc, tc.cluster+"…")
			}
		})
	}
}
