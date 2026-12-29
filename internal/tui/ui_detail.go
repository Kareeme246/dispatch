package tui

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const detailLabelWidth = 12

func renderHyperlink(st styles, url string, label string) string {
	url = strings.TrimSpace(url)
	if label == "" {
		label = url
	}
	styled := st.linkStyle.Render(label)
	if !isWebLink(url) {
		return styled
	}
	return "\x1b]8;;" + url + "\x1b\\" + styled + "\x1b]8;;\x1b\\"
}

func shortDisplayURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "https://")
	trimmed = strings.TrimPrefix(trimmed, "http://")
	return trimmed
}

type externalURLOpenedMsg struct {
	url string
	err error
}

func openExternalURLCmd(url string) tea.Cmd {
	u := strings.TrimSpace(url)
	if !isWebLink(u) {
		return nil
	}
	return func() tea.Msg {
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.Command("open", u)
		case "windows":
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
		default:
			cmd = exec.Command("xdg-open", u)
		}
		err := cmd.Start()
		return externalURLOpenedMsg{url: u, err: err}
	}
}

func renderScrolledColumn(lines []string, scroll int, height int, st styles) ([]string, int) {
	if height <= 0 {
		return nil, 0
	}
	visible := height
	showIndicator := len(lines) > height && height > 1
	if showIndicator {
		visible = height - 1
	}
	maxScroll := maxInt(0, len(lines)-visible)
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}

	end := minInt(len(lines), scroll+visible)
	out := make([]string, 0, height)
	out = append(out, lines[scroll:end]...)
	for len(out) < height {
		out = append(out, "")
	}
	if showIndicator {
		indicator := st.syncTag.Render(fmt.Sprintf("↕ %d/%d", scroll+1, maxScroll+1))
		out[height-1] = indicator
	}
	return out, scroll
}
