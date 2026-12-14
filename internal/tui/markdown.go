package tui

import (
	"regexp"
	"strings"
	"sync"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/ansi"
	glamourstyles "charm.land/glamour/v2/styles"
	xansi "github.com/charmbracelet/x/ansi"
)

type markdownKey struct {
	width int
	src   string
}

type markdownCache struct {
	mu        sync.Mutex
	renderers map[int]*glamour.TermRenderer
	lines     map[markdownKey][]string
}

const markdownCacheLimit = 256

var mdCache = &markdownCache{
	renderers: map[int]*glamour.TermRenderer{},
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
	key := markdownKey{width: width, src: src}

	mdCache.mu.Lock()
	defer mdCache.mu.Unlock()
	if lines, ok := mdCache.lines[key]; ok {
		return lines
	}
	lines := renderMarkdownLocked(src, width)
	if len(mdCache.lines) >= markdownCacheLimit {
		mdCache.lines = map[markdownKey][]string{}
	}
	mdCache.lines[key] = lines
	return lines
}

func renderMarkdownLocked(src string, width int) []string {
	r, ok := mdCache.renderers[width]
	if !ok {
		var err error
		r, err = glamour.NewTermRenderer(
			glamour.WithStyles(markdownStyle()),
			glamour.WithWordWrap(width),
			glamour.WithPreservedNewLines(),
			glamour.WithImageProtocol(ansi.ImageProtocolNone),
		)
		if err != nil {
			return wrapText(src, width)
		}
		mdCache.renderers[width] = r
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
