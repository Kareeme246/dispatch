package approval

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

const maxPromptBytes = 16 * 1024

var (
	ErrNoPrompt = errors.New("no permission prompt is visible in the agent's terminal")
	ErrClipped  = errors.New("the permission prompt does not fit the agent's terminal, so dispatch cannot show all of it")
	ErrTooLong  = errors.New("the permission prompt is too long to show")
)

type Keys struct {
	Approve []string
	Deny    []string
}

type Prompt struct {
	Text string
	Hash string
}

type Profile struct {
	Adapter string
	App     string
	Keys    Keys
	parse   func(lines []string) (text, region []string, err error)
}

var profiles = map[string]Profile{
	"claude": {Adapter: "claude", App: "claude-code", Keys: Keys{Approve: []string{"1"}, Deny: []string{"escape"}}, parse: parseClaude},
	"codex":  {Adapter: "codex", App: "codex", Keys: Keys{Approve: []string{"y"}, Deny: []string{"escape"}}, parse: parseCodex},
	"agy":    {Adapter: "agy", App: "antigravity", Keys: Keys{Approve: []string{"1"}, Deny: []string{"escape"}}, parse: parseAgy},
	"pi":     {Adapter: "pi", App: "pi", Keys: Keys{Approve: []string{"enter"}, Deny: []string{"escape"}}, parse: parsePi},
}

func ForAdapter(adapter string) (Profile, bool) {
	p, ok := profiles[strings.TrimSpace(adapter)]
	return p, ok
}

func (p Profile) Read(screen, requestID string) (Prompt, error) {
	if p.parse == nil {
		return Prompt{}, ErrNoPrompt
	}
	lines := strings.Split(Sanitize(screen), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	text, region, err := p.parse(lines)
	if err != nil {
		return Prompt{}, err
	}
	raw := strings.Join(region, "\n")
	if len(raw) > maxPromptBytes {
		return Prompt{}, ErrTooLong
	}
	sum := sha256.Sum256([]byte(p.Adapter + "\n" + requestID + "\n" + raw))
	return Prompt{Text: tidy(text), Hash: hex.EncodeToString(sum[:8])}, nil
}

func tidy(lines []string) string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue
		}
		out = append(out, line)
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

func Sanitize(s string) string {
	s = strings.ReplaceAll(ansi.Strip(s), "\r\n", "\n")
	s = strings.ReplaceAll(s, "\t", "    ")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case unicode.IsControl(r):
			return -1
		case unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
			return unicode.ReplacementChar
		default:
			return r
		}
	}, s)
}
