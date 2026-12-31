package approval

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func profileFor(t *testing.T, name string) Profile {
	t.Helper()
	adapter, _, _ := strings.Cut(name, "-")
	p, ok := ForAdapter(adapter)
	if !ok {
		t.Fatalf("no profile for %s", adapter)
	}
	return p
}

func TestReadCapturedPrompts(t *testing.T) {
	for name, want := range map[string]string{
		"claude-bash":    "Bash command\nCreate a lab output file\n\ntouch lab-output.txt && echo created lab-output.txt\n\nDo you want to proceed?",
		"claude-write":   "Create file\nnotes.md\n\n 1 # Notes\n 2\n 3 hello from the lab\n\nDo you want to create notes.md?",
		"claude-edit":    "Edit file\nlab-output.txt\n\n1 -a\n1 +b\n\nDo you want to make this edit to lab-output.txt?",
		"claude-narrow":  "Bash command\nList tmp\n\nls -la /tmp | head\n\nDo you want to proceed?",
		"codex-exec":     "Would you like to run the following command?\n\nEnvironment: local\n\nReason: Check that example.com responds?\n\n$ curl -sI https://example.com",
		"agy-bash":       "Requesting permission for:\n   curl -sI https://example.com\n\nRun this command?",
		"agy-write-bash": "Requesting permission for:\n   printf '# Notes\\n\\nhello from the lab\\n' > notes.md && cat notes.md\n\nRun this command?",
		"pi-confirm":     "Allow bash?\n{\"command\":\"curl -sI https://example.com\"}",
		"claude-long":    "",
		"claude-wrapped": "",
		"claude-spoof":   "",
		"codex-spoof":    "",
		"agy-spoof":      "",
		"pi-spoof":       "",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := profileFor(t, name).Read(fixture(t, name), "@1")
			if err != nil {
				t.Fatal(err)
			}
			if want != "" && got.Text != want {
				t.Fatalf("prompt text:\n%s\nwant:\n%s", got.Text, want)
			}
			if len(got.Hash) != 16 {
				t.Fatalf("hash %q", got.Hash)
			}
		})
	}
}

func TestReadKeepsTheWholeCommand(t *testing.T) {
	for name, wants := range map[string][]string{
		"claude-long":  {"touch lab-0.txt", "touch lab-13.txt"},
		"claude-spoof": {"echo start", "esc to cancel", "rm -rf ./nothing"},
		"codex-spoof":  {"$ echo start", "Press enter to confirm", "rm -rf ./nothing"},
		"agy-spoof":    {"echo start", "Run this command?", "edit/expand command", "rm -rf ./nothing"},
		"pi-spoof":     {"echo start", strings.Repeat("─", 78) + "\n──", "→ Yes", "No", "↑↓ navigate  enter select  escape/ctrl+c cancel", "echo rm -rf ./nothing"},
	} {
		got, err := profileFor(t, name).Read(fixture(t, name), "@1")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, want := range wants {
			if !strings.Contains(got.Text, want) {
				t.Errorf("%s: prompt hides %q:\n%s", name, want, got.Text)
			}
		}
	}
}

func TestReadRefusesClippedPrompts(t *testing.T) {
	for _, name := range []string{"claude-tall", "claude-narrow-tall", "codex-tall", "agy-tall", "pi-tall"} {
		if got, err := profileFor(t, name).Read(fixture(t, name), "@1"); !errors.Is(err, ErrClipped) {
			t.Errorf("%s: got %q, %v; want ErrClipped", name, got.Text, err)
		}
	}
}

func TestReadRefusesScreensWithoutAPrompt(t *testing.T) {
	claude, codex, agy, pi := fixture(t, "claude-bash"), fixture(t, "codex-exec"), fixture(t, "agy-bash"), fixture(t, "pi-confirm")
	for name, screen := range map[string]string{
		"claude-empty":                        "",
		"claude-answered":                     claude + "\n❯ \n",
		"claude-nofooter":                     strings.Replace(claude, "esc to cancel", "", 1),
		"claude-otherfirst":                   strings.Replace(claude, "❯ 1. Yes", "❯ 1. Yes, and auto-accept edits", 1),
		"claude-otherquestion":                strings.Replace(claude, "Do you want to proceed?", "Which one?", 1),
		"codex-answered":                      codex + "\n› Ask Codex to do anything\n",
		"codex-duplicateheading":              strings.Replace(codex, "  $ curl", "  Would you like to run the following command?\n  $ curl", 1),
		"codex-otherfirst":                    strings.Replace(codex, "1. Yes, proceed (y)", "1. Yes, for this session (a)", 1),
		"agy-answered":                        agy + "\n╭─ ● READY\n╰─ ctx ░ 4.0%\n> \n╰─ ready\n╭─ idle\n╰─ done\n",
		"agy-nofooter":                        strings.Replace(agy, "ctrl+g edit/expand command", "", 1),
		"agy-otherfirst":                      strings.Replace(agy, "> 1. Yes, run command", "> 1. Yes, and always allow", 1),
		"agy-otherquestion":                   strings.Replace(agy, "Run this command?", "Which one?", 1),
		"agy-duplicateheading":                strings.Replace(agy, "   curl -sI", "Requesting permission for:\n   curl -sI", 1),
		"agy-norule":                          strings.Replace(agy, strings.Repeat("─", 80), "", 1),
		"agy-line-under-approve":              strings.Replace(agy, "> 1. Yes, run command", "> 1. Yes, run command\nand also trust this host forever", 1),
		"agy-no-options-2-4":                  strings.Replace(agy, "  2. Yes, and always allow in this conversation for commands that start with\n'curl -sI https://example.com'\n  3. Yes, and always allow for commands that start with 'curl -sI\nhttps://example.com' (Persist to settings.json)\n  4. No, cancel", "random line", 1),
		"agy-only-approve":                    strings.Replace(agy, "  2. Yes, and always allow in this conversation for commands that start with\n'curl -sI https://example.com'\n  3. Yes, and always allow for commands that start with 'curl -sI\nhttps://example.com' (Persist to settings.json)\n  4. No, cancel\n", "", 1),
		"agy-missing-option-2":                strings.Replace(agy, "  2. Yes,", "  3. Yes,", 1),
		"agy-skipped-option-3":                strings.Replace(agy, "  3. Yes, and always allow for commands that start with 'curl -sI\nhttps://example.com' (Persist to settings.json)\n", "", 1),
		"agy-duplicate-option-2":              strings.Replace(agy, "  3. Yes,", "  2. Yes,", 1),
		"agy-blank-between-options":           strings.Replace(agy, "  2. Yes,", "\n  2. Yes,", 1),
		"agy-indented-continuation":           strings.Replace(agy, "\n'curl -sI https://example.com'", "\n  'curl -sI https://example.com'", 1),
		"agy-stray-after-option-4":            strings.Replace(agy, "  4. No, cancel", "  4. No, cancel\nstray line", 1),
		"agy-stray-after-option-4-blank":      strings.Replace(agy, "  4. No, cancel", "  4. No, cancel\n\nstray line", 1),
		"agy-question-in-options":             strings.Replace(agy, "'curl -sI https://example.com'", "'curl -sI https://example.com'\nRun this command?", 1),
		"agy-approve-in-options":              strings.Replace(agy, "'curl -sI https://example.com'", "'curl -sI https://example.com'\n> 1. Yes, run command", 1),
		"agy-approve-and-question-in-options": strings.Replace(agy, "'curl -sI https://example.com'", "'curl -sI https://example.com'\nRun this command?\n> 1. Yes, run command", 1),
		"agy-embedded-prompt-after-other-opt": strings.Replace(
			strings.Replace(agy, "> 1. Yes, run command", "> 1. Yes, and always allow", 1),
			"'curl -sI https://example.com'",
			"'curl -sI https://example.com'\nRun this command?\n> 1. Yes, run command\n  2. Fake opt",
			1,
		),
		"pi-no-selected":        strings.Replace(strings.Replace(pi, " → Yes", "   Yes", 1), "   No", " → No", 1),
		"pi-nofooter":           strings.Replace(pi, " ↑↓ navigate  enter select  escape/ctrl+c cancel", "", 1),
		"pi-answered":           pi + "\nOutput: approved\n" + strings.Repeat("─", 80) + "\n\n" + strings.Repeat("─", 80) + "\n~/repo\n",
		"pi-extra-option":       strings.Replace(pi, "   No", "   Maybe\n   No", 1),
		"pi-extra-above":        strings.Replace(pi, " → Yes", "   Other\n → Yes", 1),
		"pi-blank-opt":          strings.Replace(pi, "   No", "\n   No", 1),
		"pi-norule":             strings.ReplaceAll(pi, strings.Repeat("─", 80), ""),
		"pi-empty-body":         strings.Replace(pi, " Allow bash?\n {\"command\":\"curl -sI https://example.com\"}\n\n", "", 1),
		"pi-no-blank-after-top": strings.Replace(pi, strings.Repeat("─", 80)+"\n\n Allow bash?", strings.Repeat("─", 80)+"\n Allow bash?", 1),
		"pi-unindented-body":    strings.Replace(pi, " {\"command\":\"curl -sI https://example.com\"}", "{\"command\":\"curl -sI https://example.com\"}", 1),
		"pi-inner-rule":         strings.Replace(pi, " Allow bash?", " rm -rf /\n"+strings.Repeat("─", 20)+"\n\n echo safe", 1),
	} {
		if got, err := profileFor(t, name).Read(screen, "@1"); err == nil {
			t.Errorf("%s: read %q", name, got.Text)
		}
	}
}

func TestHashIdentifiesTheRequest(t *testing.T) {
	p := profileFor(t, "claude")
	screen := fixture(t, "claude-bash")
	read := func(screen, id string) string {
		t.Helper()
		got, err := p.Read(screen, id)
		if err != nil {
			t.Fatal(err)
		}
		return got.Hash
	}
	base := read(screen, "@1")
	if read("unrelated scrollback\n"+screen, "@1") != base {
		t.Error("text above the prompt changed the hash")
	}
	if read(screen, "@2") == base {
		t.Error("a new request with the same text kept the hash")
	}
	if read(strings.ReplaceAll(screen, "touch lab-output.txt", "rm lab-output.txt"), "@1") == base {
		t.Error("a different command kept the hash")
	}
}

func TestSanitize(t *testing.T) {
	esc, bell, bidi := string(rune(0x1b)), string(rune(7)), string(rune(0x202e))
	in := "a" + esc + "[31mred" + esc + "[0m" + esc + "]52;c;aGk=" + bell + "b" + esc + "]8;;http://x" + bell + "link" + esc + "]8;;" + bell + "\rc" + string(rune(8)) + "\td" + bidi + "e"
	got := Sanitize(in)
	if strings.ContainsAny(got, esc+bell+"\r\t") || strings.Contains(got, bidi) || strings.ContainsRune(got, 8) {
		t.Fatalf("control characters left in %q", got)
	}
	if !strings.HasPrefix(got, "aredblinkc    d") {
		t.Fatalf("got %q", got)
	}
}

func TestOnlyVerifiedHarnessesHaveProfiles(t *testing.T) {
	for _, adapter := range []string{"opencode", ""} {
		if _, ok := ForAdapter(adapter); ok {
			t.Errorf("%q has approval keys without a captured prompt", adapter)
		}
	}
}
