package tui

import (
	"regexp"
	"strings"
	"sync"

	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/ansi"
	glamourstyles "github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

type markdownKey struct {
	width   int
	profile termenv.Profile
	src     string
}

type rendererKey struct {
	width   int
	profile termenv.Profile
}

type markdownCache struct {
	mu        sync.Mutex
	renderers map[rendererKey]*glamour.TermRenderer
	lines     map[markdownKey][]string
}

const markdownCacheLimit = 256

var mdCache = &markdownCache{
	renderers: map[rendererKey]*glamour.TermRenderer{},
	lines:     map[markdownKey][]string{},
}

var trailingPad = regexp.MustCompile(`(?:[ \t]|\x1b\[[0-9;]*m)+$`)

func markdownStyle() ansi.StyleConfig {
	cfg := glamourstyles.DarkStyleConfig
	zero := uint(0)
	cfg.Document.Margin = &zero
	cfg.Document.BlockPrefix = ""
	cfg.Document.BlockSuffix = ""
	return cfg
}

func renderMarkdown(src string, width int) []string {
	src = strings.TrimSpace(strings.ReplaceAll(src, "\r\n", "\n"))
	if src == "" {
		return nil
	}
	width = maxInt(10, width)
	key := markdownKey{width: width, profile: lipgloss.ColorProfile(), src: src}

	mdCache.mu.Lock()
	defer mdCache.mu.Unlock()
	if lines, ok := mdCache.lines[key]; ok {
		return lines
	}
	lines := renderMarkdownLocked(src, width, key.profile)
	if len(mdCache.lines) >= markdownCacheLimit {
		mdCache.lines = map[markdownKey][]string{}
	}
	mdCache.lines[key] = lines
	return lines
}

func renderMarkdownLocked(src string, width int, profile termenv.Profile) []string {
	rk := rendererKey{width: width, profile: profile}
	r, ok := mdCache.renderers[rk]
	if !ok {
		var err error
		r, err = glamour.NewTermRenderer(
			glamour.WithStyles(markdownStyle()),
			glamour.WithWordWrap(width),
			glamour.WithPreservedNewLines(),
			glamour.WithColorProfile(profile),
		)
		if err != nil {
			return wrapText(src, width)
		}
		mdCache.renderers[rk] = r
	}
	out, err := r.Render(src)
	if err != nil {
		return wrapText(src, width)
	}
	return tidyMarkdownLines(strings.Split(out, "\n"), width)
}

func tidyMarkdownLines(raw []string, width int) []string {
	lines := make([]string, 0, len(raw))
	blank := true
	for _, line := range raw {
		hadStyle := strings.Contains(line, "\x1b[")
		line = trailingPad.ReplaceAllString(line, "")
		if xansi.StringWidth(line) == 0 {
			if !blank {
				lines = append(lines, "")
			}
			blank = true
			continue
		}
		if xansi.StringWidth(line) > width {
			line = xansi.Truncate(line, width, "…")
		}
		if hadStyle {
			line += "\x1b[0m"
		}
		lines = append(lines, line)
		blank = false
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
