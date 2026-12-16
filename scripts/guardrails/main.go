package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const (
	baselineDir = "scripts/baselines"
	baseRef     = "origin/main"
	sizeWarn    = 900
	sizeFail    = 1200
	designDir   = "internal/tui/"
	tokenFile   = "internal/tui/styles.go"
)

const editorconfig = `root = true

[*]
charset = utf-8
end_of_line = lf
insert_final_newline = true
trim_trailing_whitespace = true
indent_style = space
indent_size = 2

[*.{swift,py,rs}]
indent_size = 4

[{*.go,go.mod,go.sum,Makefile,*.pbxproj}]
indent_style = tab
`

var (
	goDirective    = regexp.MustCompile(`^//(go:|line |export |extern |\s*\+build )`)
	goSuppression  = regexp.MustCompile(`^//\s*(nolint\b|lint:ignore\b|lint:file-ignore\b)`)
	shSuppression  = regexp.MustCompile(`#\s*shellcheck\s+disable=`)
	shDirective    = regexp.MustCompile(`#\s*shellcheck\s+(source|shell|external-sources)=`)
	hexColour      = regexp.MustCompile(`^"#(?:[0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})"$`)
	exactVersion   = regexp.MustCompile(`(?m)^GOLANGCI_LINT_VERSION="(\d+\.\d+\.\d+)"$`)
	goModVersion   = regexp.MustCompile(`(?m)^go \d+\.\d+\.\d+$`)
	spacingMethods = map[string]bool{
		"Padding": true, "PaddingTop": true, "PaddingRight": true, "PaddingBottom": true, "PaddingLeft": true,
		"Margin": true, "MarginTop": true, "MarginRight": true, "MarginBottom": true, "MarginLeft": true,
	}
	colourFuncs = map[string]bool{"Color": true, "ANSIColor": true, "RGBColor": true}
)

type counter func(files []string) (map[string]int, error)

type ratchet struct {
	count counter
	what  string
	exact bool
}

var ratchets = map[string]ratchet{
	"comments":     {count: countComments, what: "code comments (decisions belong in docs)"},
	"suppressions": {count: countSuppressions, what: "lint suppressions"},
	"design":       {count: countDesign, what: "raw design values (use the tokens in " + tokenFile + ")"},
	"size":         {count: countSizes, what: "lines", exact: true},
}

var order = []string{"comments", "suppressions", "design", "size", "baselines", "tools", "editorconfig"}

func main() {
	write := false
	var names []string
	for _, arg := range os.Args[1:] {
		switch {
		case arg == "--write-baseline":
			write = true
		case strings.HasPrefix(arg, "--"):
			usage("unknown flag: " + arg)
		default:
			names = append(names, arg)
		}
	}
	if len(names) == 0 || slices.Contains(names, "all") {
		names = order
	}
	for _, name := range names {
		if !slices.Contains(order, name) {
			usage("unknown check: " + name)
		}
	}
	problems, err := run(names, write)
	if err != nil {
		fmt.Fprintln(os.Stderr, "guardrails:", err)
		os.Exit(2)
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if len(problems) > 0 {
		fmt.Fprintf(os.Stderr, "guardrails: %d problem(s)\n", len(problems))
		os.Exit(1)
	}
	if !write {
		fmt.Printf("guardrails: %s ok\n", strings.Join(names, ", "))
	}
}

func usage(msg string) {
	fmt.Fprintf(os.Stderr, "%s\nusage: guardrails [%s|all] [--write-baseline]\n", msg, strings.Join(order, "|"))
	os.Exit(2)
}

func run(names []string, write bool) ([]string, error) {
	files, err := trackedFiles()
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, name := range names {
		var found []string
		switch {
		case ratchets[name].count != nil:
			found, err = checkRatchet(name, files, write)
		case write:
			continue
		case name == "baselines":
			found, err = checkShrinkOnly()
		case name == "tools":
			found, err = checkTools()
		case name == "editorconfig":
			found, err = checkEditorconfig()
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		problems = append(problems, found...)
	}
	return problems, nil
}

func git(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	return string(out), err
}

func trackedFiles() ([]string, error) {
	out, err := git("ls-files", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	var files []string
	for _, path := range strings.Split(out, "\x00") {
		if path == "" || strings.HasPrefix(path, baselineDir+"/") {
			continue
		}
		if info, statErr := os.Stat(path); statErr == nil && info.Mode().IsRegular() {
			files = append(files, path)
		}
	}
	return files, nil
}

func withExt(files []string, exts ...string) []string {
	var out []string
	for _, f := range files {
		if slices.Contains(exts, filepath.Ext(f)) {
			out = append(out, f)
		}
	}
	return out
}

type comment struct{ kind string }

func goComments(path string) ([]comment, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	var out []comment
	for _, group := range file.Comments {
		for _, c := range group.List {
			switch {
			case goSuppression.MatchString(c.Text):
				out = append(out, comment{"suppression"})
			case goDirective.MatchString(c.Text):
				out = append(out, comment{"directive"})
			default:
				out = append(out, comment{"comment"})
			}
		}
	}
	return out, nil
}

func shellComments(path string) ([]comment, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []comment
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for number := 1; scanner.Scan(); number++ {
		body, ok := shellCommentOf(scanner.Text())
		if !ok {
			continue
		}
		switch {
		case number == 1 && strings.HasPrefix(body, "#!"):
			out = append(out, comment{"directive"})
		case shSuppression.MatchString(body):
			out = append(out, comment{"suppression"})
		case shDirective.MatchString(body):
			out = append(out, comment{"directive"})
		default:
			out = append(out, comment{"comment"})
		}
	}
	return out, scanner.Err()
}

func shellCommentOf(line string) (string, bool) {
	var quote rune
	previous := ' '
	for i, char := range line {
		switch {
		case quote != 0:
			if char == quote && previous != '\\' {
				quote = 0
			}
		case char == '\'' || char == '"':
			quote = char
		case char == '#' && strings.ContainsRune(" \t;", previous):
			return line[i:], true
		}
		previous = char
	}
	return "", false
}

func commentsOf(path string) ([]comment, error) {
	if filepath.Ext(path) == ".go" {
		return goComments(path)
	}
	return shellComments(path)
}

func countKind(files []string, kind string) (map[string]int, error) {
	counts := map[string]int{}
	for _, path := range withExt(files, ".go", ".sh") {
		comments, err := commentsOf(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		n := 0
		for _, c := range comments {
			if c.kind == kind {
				n++
			}
		}
		if n > 0 {
			counts[path] = n
		}
	}
	return counts, nil
}

func countComments(files []string) (map[string]int, error) { return countKind(files, "comment") }

func countSuppressions(files []string) (map[string]int, error) {
	return countKind(files, "suppression")
}

func countDesign(files []string) (map[string]int, error) {
	counts := map[string]int{}
	for _, path := range withExt(files, ".go") {
		if !strings.HasPrefix(path, designDir) || path == tokenFile || strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if n := designLeaks(file); n > 0 {
			counts[path] = n
		}
	}
	return counts, nil
}

func designLeaks(file *ast.File) int {
	leaks := 0
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.BasicLit:
			if n.Kind == token.STRING && hexColour.MatchString(n.Value) {
				leaks++
			}
		case *ast.CallExpr:
			leaks += rawCallArgs(n)
		}
		return true
	})
	return leaks
}

func rawCallArgs(call *ast.CallExpr) int {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return 0
	}
	leaks := 0
	for _, arg := range call.Args {
		lit, isLit := arg.(*ast.BasicLit)
		if !isLit {
			continue
		}
		spacing := spacingMethods[sel.Sel.Name] && lit.Kind == token.INT && lit.Value != "0"
		colour := colourFuncs[sel.Sel.Name] && !hexColour.MatchString(lit.Value)
		if spacing || colour {
			leaks++
		}
	}
	return leaks
}

func countSizes(files []string) (map[string]int, error) {
	counts := map[string]int{}
	for _, path := range withExt(files, ".go", ".sh") {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		lines := bytes.Count(data, []byte("\n"))
		if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
			lines++
		}
		if lines > sizeWarn {
			counts[path] = lines
		}
	}
	return counts, nil
}

func baselinePath(name string) string { return filepath.Join(baselineDir, name+".txt") }

func parseBaseline(text string) (map[string]int, error) {
	entries := map[string]int{}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		path, count, ok := strings.Cut(line, "\t")
		n, err := strconv.Atoi(count)
		if !ok || err != nil {
			return nil, fmt.Errorf("malformed baseline line %q", line)
		}
		entries[path] = n
	}
	return entries, nil
}

func readBaseline(name string) (map[string]int, error) {
	data, err := os.ReadFile(baselinePath(name))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]int{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parseBaseline(string(data))
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func writeBaseline(name string, counts map[string]int) error {
	var b strings.Builder
	for _, path := range sortedKeys(counts) {
		fmt.Fprintf(&b, "%s\t%d\n", path, counts[path])
	}
	if err := os.MkdirAll(baselineDir, 0o750); err != nil {
		return err
	}
	return os.WriteFile(baselinePath(name), []byte(b.String()), 0o600)
}

func checkRatchet(name string, files []string, write bool) ([]string, error) {
	r := ratchets[name]
	current, err := r.count(files)
	if err != nil {
		return nil, err
	}
	tracked := current
	if name == "size" {
		tracked = map[string]int{}
		for path, n := range current {
			if n > sizeFail {
				tracked[path] = n
			}
		}
	}
	if write {
		fmt.Printf("%s: baseline written (%d files)\n", name, len(tracked))
		return nil, writeBaseline(name, tracked)
	}
	baseline, err := readBaseline(name)
	if err != nil {
		return nil, err
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, name+": "+fmt.Sprintf(format, args...)) }
	for _, path := range sortedKeys(tracked) {
		n := tracked[path]
		allowed, known := baseline[path]
		switch {
		case !known && name == "size":
			add("%s: %d lines, over the %d-line cap", path, n, sizeFail)
		case !known:
			add("%s: %d %s, none allowed", path, n, r.what)
		case n > allowed:
			add("%s: %d %s, baseline allows %d", path, n, r.what, allowed)
		case n < allowed && r.exact:
			add("%s: %d %s, baseline says %d; run with --write-baseline", path, n, r.what, allowed)
		case n < allowed:
			add("%s: %d %s, baseline says %d (stale entry); run with --write-baseline", path, n, r.what, allowed)
		}
	}
	for _, path := range sortedKeys(baseline) {
		if _, ok := tracked[path]; !ok {
			add("%s: stale baseline entry (%d); run with --write-baseline", path, baseline[path])
		}
	}
	if name == "size" {
		for _, path := range sortedKeys(current) {
			if current[path] <= sizeFail {
				fmt.Fprintf(os.Stderr, "warning: %s has %d lines (warns over %d, fails over %d)\n",
					path, current[path], sizeWarn, sizeFail)
			}
		}
	}
	return problems, nil
}

func checkShrinkOnly() ([]string, error) {
	out, err := git("merge-base", "HEAD", baseRef)
	if err != nil {
		return nil, fmt.Errorf("cannot find the merge base with %s; fetch it first: %w", baseRef, err)
	}
	base := strings.TrimSpace(out)
	var problems []string
	for _, name := range order {
		if ratchets[name].count == nil {
			continue
		}
		previous, showErr := git("show", base+":"+baselineDir+"/"+name+".txt")
		if showErr != nil {
			continue
		}
		before, parseErr := parseBaseline(previous)
		if parseErr != nil {
			return nil, parseErr
		}
		now, readErr := readBaseline(name)
		if readErr != nil {
			return nil, readErr
		}
		for _, path := range sortedKeys(now) {
			was, known := before[path]
			switch {
			case !known:
				problems = append(problems, fmt.Sprintf("baselines: %s gained a new entry for %s; fix the code instead", name, path))
			case now[path] > was:
				problems = append(problems, fmt.Sprintf("baselines: %s grew for %s (%d -> %d); baselines may only shrink", name, path, was, now[path]))
			}
		}
	}
	return problems, nil
}

func checkTools() ([]string, error) {
	verify, err := os.ReadFile("scripts/verify.sh")
	if err != nil {
		return nil, err
	}
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		return nil, err
	}
	var problems []string
	if !exactVersion.Match(verify) {
		problems = append(problems, "tools: scripts/verify.sh must pin GOLANGCI_LINT_VERSION to one exact release")
	}
	if !goModVersion.Match(mod) {
		problems = append(problems, "tools: go.mod must pin the go version (and so gofmt) to one exact release")
	}
	return problems, nil
}

func checkEditorconfig() ([]string, error) {
	data, err := os.ReadFile(".editorconfig")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if string(data) != editorconfig {
		return []string{".editorconfig: must match the fleet standard file byte for byte"}, nil
	}
	return nil, nil
}
