package sandboxboard

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Kareeme246/dispatch/internal/sandbox"
)

const (
	maxBridgeLineBytes  = 512 << 10
	maxBridgeConcurrent = 8
	shortCommandTimeout = 30 * time.Second
	maxInboxFiles       = 8
	maxInboxBatchBytes  = sandbox.MaxFilesIn - 64<<10
	maxInboxFileBytes   = maxInboxBatchBytes - 4096
	maxInboxTotalBytes  = 8 << 20
	sandboxInboxRelDir  = "dispatch/run/lavish-inbox"
	sandboxArtifactRel  = "dispatch/run/artifacts"
)

var (
	safePlaybookName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	statePathToken   = regexp.MustCompile(`[^\s"'<>|,]+`)
)

type bridgeFrame struct {
	Type       string   `json:"type"`
	ID         int      `json:"id"`
	Args       []string `json:"args,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	ReplyStdin string   `json:"reply_stdin,omitempty"`
}

type bridgeResponse struct {
	Type     string `json:"type"`
	ID       int    `json:"id"`
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

type BridgeConfig struct {
	Manager        *Manager
	SandboxHome    string
	ArtifactDir    string
	SyncArtifacts  func(context.Context) error
	CopyIn         func(context.Context, map[string]sandbox.File) error
	OnBoardURL     func(context.Context, string)
	OnBoardEnded   func(context.Context)
	OnBoardChanged func(context.Context)
}

func RunBridge(ctx context.Context, stream io.ReadWriter, cfg BridgeConfig) error {
	var (
		writeMu  sync.Mutex
		inflight sync.Mutex
		cancels  = map[int]context.CancelFunc{}
		sem      = make(chan struct{}, maxBridgeConcurrent)
		wg       sync.WaitGroup
	)
	send := func(resp bridgeResponse) {
		raw, err := json.Marshal(resp)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = stream.Write(append(raw, '\n'))
		writeMu.Unlock()
	}

	defer func() {
		inflight.Lock()
		for _, cancel := range cancels {
			cancel()
		}
		inflight.Unlock()
		wg.Wait()
	}()

	reader := bufio.NewReaderSize(stream, 64<<10)
	for {
		line, err := readLineLimited(reader, maxBridgeLineBytes)
		if err != nil {
			if errors.Is(err, io.EOF) || ctx.Err() != nil {
				return nil
			}
			return err
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		var frame bridgeFrame
		if err := json.Unmarshal([]byte(trimmed), &frame); err != nil {
			continue
		}
		switch frame.Type {
		case "cancel":
			inflight.Lock()
			if cancel, ok := cancels[frame.ID]; ok {
				cancel()
			}
			inflight.Unlock()
		case "req":
			select {
			case sem <- struct{}{}:
			default:
				send(bridgeResponse{
					Type:     "resp",
					ID:       frame.ID,
					ExitCode: 1,
					Stderr:   "lavish-axi: too many concurrent requests from sandbox\n",
				})
				continue
			}
			reqCtx, cancel := context.WithCancel(ctx)
			inflight.Lock()
			cancels[frame.ID] = cancel
			inflight.Unlock()

			wg.Add(1)
			go func(f bridgeFrame, c context.Context, stop context.CancelFunc) {
				defer wg.Done()
				defer func() { <-sem }()
				defer func() {
					stop()
					inflight.Lock()
					delete(cancels, f.ID)
					inflight.Unlock()
				}()
				resp := handleBridgeRequest(c, f, cfg)
				resp.Type = "resp"
				resp.ID = f.ID
				send(resp)
			}(frame, reqCtx, cancel)
		}
	}
}

func readLineLimited(r *bufio.Reader, limit int) (string, error) {
	var buf strings.Builder
	for {
		chunk, isPrefix, err := r.ReadLine()
		if len(chunk) > 0 {
			if buf.Len()+len(chunk) > limit {
				for isPrefix && err == nil {
					_, isPrefix, err = r.ReadLine()
				}
				return "", errors.New("bridge frame exceeded size limit")
			}
			buf.Write(chunk)
		}
		if err != nil {
			return buf.String(), err
		}
		if !isPrefix {
			return buf.String(), nil
		}
	}
}

type parsedCommand struct {
	kind       string
	hostArgs   []string
	needsSync  bool
	longLived  bool
	hostFile   string
	sandboxDir string
	replyStdin string
}

func handleBridgeRequest(ctx context.Context, frame bridgeFrame, cfg BridgeConfig) bridgeResponse {
	parsed, err := validateCommand(frame.Args, frame.Cwd, frame.ReplyStdin, cfg.SandboxHome, cfg.ArtifactDir)
	if err != nil {
		return bridgeResponse{ExitCode: 1, Stderr: "lavish-axi: " + err.Error() + "\n"}
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if !parsed.longLived {
		runCtx, cancel = context.WithTimeout(ctx, shortCommandTimeout)
		defer cancel()
	}
	if parsed.needsSync && cfg.SyncArtifacts != nil {
		if err := cfg.SyncArtifacts(runCtx); err != nil {
			return bridgeResponse{ExitCode: 1, Stderr: "lavish-axi: sync artifacts from sandbox: " + err.Error() + "\n"}
		}
	}
	if parsed.hostFile != "" {
		info, err := os.Stat(parsed.hostFile)
		if err != nil || !info.Mode().IsRegular() {
			return bridgeResponse{
				ExitCode: 1,
				Stderr:   fmt.Sprintf("lavish-axi: HTML artifact not found in $DISPATCH_ARTIFACT_DIR (%s)\n", filepath.Base(parsed.hostFile)),
			}
		}
	}
	var stdin io.Reader
	if parsed.replyStdin != "" {
		stdin = strings.NewReader(parsed.replyStdin)
	}
	res, err := cfg.Manager.RunCLI(runCtx, stdin, parsed.hostArgs...)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return bridgeResponse{ExitCode: 130}
		}
		return bridgeResponse{ExitCode: 1, Stderr: "lavish-axi: " + err.Error() + "\n"}
	}
	stdout := res.Stdout
	stderr := res.Stderr
	if parsed.kind == "poll" && res.ExitCode == 0 && cfg.CopyIn != nil {
		stdout = forwardStateFiles(runCtx, stdout, cfg.Manager.StateDir(), cfg.SandboxHome, cfg.CopyIn)
	}
	sandboxInboxDir := path.Join(cfg.SandboxHome, sandboxInboxRelDir)
	stdout = redactHostPaths(stdout, cfg.ArtifactDir, parsed.sandboxDir, cfg.Manager.StateDir(), sandboxInboxDir)
	stderr = redactHostPaths(stderr, cfg.ArtifactDir, parsed.sandboxDir, cfg.Manager.StateDir(), sandboxInboxDir)
	if parsed.kind == "open" && res.ExitCode == 0 && res.BoardURL != "" && cfg.OnBoardURL != nil {
		cfg.OnBoardURL(runCtx, res.BoardURL)
	}
	if parsed.kind == "end" && res.ExitCode == 0 && cfg.OnBoardEnded != nil {
		cfg.OnBoardEnded(runCtx)
	}
	if (parsed.kind == "poll" || parsed.kind == "reply") && res.ExitCode == 0 && cfg.OnBoardChanged != nil {
		cfg.OnBoardChanged(runCtx)
	}
	return bridgeResponse{
		ExitCode: res.ExitCode,
		Stdout:   stdout,
		Stderr:   stderr,
	}
}

func validateCommand(args []string, cwd, replyStdin, sandboxHome, hostArtifactDir string) (parsedCommand, error) {
	sandboxArtDir := path.Join(sandboxHome, sandboxArtifactRel)
	if len(args) == 0 {
		return parsedCommand{kind: "info", hostArgs: nil, sandboxDir: sandboxArtDir}, nil
	}
	first := args[0]
	switch first {
	case "--help", "-h", "--version", "-V", "design":
		if len(args) > 2 {
			return parsedCommand{}, fmt.Errorf("too many arguments for %s", first)
		}
		if len(args) == 2 && args[1] != "--help" && args[1] != "-h" {
			return parsedCommand{}, fmt.Errorf("unsupported argument %q for %s", args[1], first)
		}
		return parsedCommand{kind: "info", hostArgs: args, sandboxDir: sandboxArtDir}, nil
	case "playbook":
		if len(args) == 1 {
			return parsedCommand{kind: "info", hostArgs: args, sandboxDir: sandboxArtDir}, nil
		}
		if len(args) == 2 && (args[1] == "--help" || args[1] == "-h" || safePlaybookName.MatchString(args[1])) {
			return parsedCommand{kind: "info", hostArgs: args, sandboxDir: sandboxArtDir}, nil
		}
		return parsedCommand{}, fmt.Errorf("unsupported playbook arguments")
	case "libraries":
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--help", "-h":
			case "--search", "--library":
				if i+1 >= len(args) {
					return parsedCommand{}, fmt.Errorf("%s requires a value", args[i])
				}
				i++
			default:
				return parsedCommand{}, fmt.Errorf("unsupported flag %q for libraries", args[i])
			}
		}
		return parsedCommand{kind: "info", hostArgs: args, sandboxDir: sandboxArtDir}, nil
	case "share":
		return parsedCommand{}, errors.New("publishing sandboxed boards to third-party hosts is disabled")
	case "stop", "server", "setup", "export":
		return parsedCommand{}, fmt.Errorf("%s is managed by dispatch on the host", first)
	case "poll":
		return validatePollCommand(args[1:], cwd, replyStdin, sandboxArtDir, hostArtifactDir)
	case "reply":
		return validateReplyCommand(args[1:], cwd, replyStdin, sandboxArtDir, hostArtifactDir)
	case "end":
		return validateEndCommand(args[1:], cwd, sandboxArtDir, hostArtifactDir)
	default:
		if strings.HasPrefix(first, "-") {
			return parsedCommand{}, fmt.Errorf("unsupported flag %q", first)
		}
		return validateOpenCommand(args, cwd, sandboxArtDir, hostArtifactDir)
	}
}

func validateOpenCommand(args []string, cwd, sandboxArtDir, hostArtifactDir string) (parsedCommand, error) {
	var fileArg string
	hostArgs := make([]string, 0, len(args)+1)
	for _, a := range args {
		switch a {
		case "--help", "-h":
			return parsedCommand{kind: "info", hostArgs: []string{"--help"}, sandboxDir: sandboxArtDir}, nil
		case "--no-open":
		case "--no-gate", "--reopen":
			hostArgs = append(hostArgs, a)
		default:
			if strings.HasPrefix(a, "-") {
				return parsedCommand{}, fmt.Errorf("unsupported flag %q", a)
			}
			if fileArg != "" {
				return parsedCommand{}, errors.New("expected a single HTML file path")
			}
			fileArg = a
		}
	}
	hostFile, err := mapArtifactFile(fileArg, cwd, sandboxArtDir, hostArtifactDir)
	if err != nil {
		return parsedCommand{}, err
	}
	finalArgs := append([]string{hostFile, "--no-open"}, hostArgs...)
	return parsedCommand{
		kind:       "open",
		hostArgs:   finalArgs,
		needsSync:  true,
		hostFile:   hostFile,
		sandboxDir: sandboxArtDir,
	}, nil
}

func validatePollCommand(args []string, cwd, replyStdin, sandboxArtDir, hostArtifactDir string) (parsedCommand, error) {
	var fileArg string
	hostArgs := []string{"poll"}
	useStdin := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--help", "-h":
			return parsedCommand{kind: "info", hostArgs: []string{"poll", "--help"}, sandboxDir: sandboxArtDir}, nil
		case "--agent-reply":
			if i+1 >= len(args) {
				return parsedCommand{}, errors.New("--agent-reply requires a value")
			}
			hostArgs = append(hostArgs, "--agent-reply", args[i+1])
			i++
		case "--agent-reply-file":
			if i+1 >= len(args) {
				return parsedCommand{}, errors.New("--agent-reply-file requires a value")
			}
			if args[i+1] != "-" {
				return parsedCommand{}, errors.New("--agent-reply-file must be buffered by the sandbox shim")
			}
			useStdin = true
			hostArgs = append(hostArgs, "--agent-reply-file", "-")
			i++
		case "--timeout-ms":
			if i+1 >= len(args) {
				return parsedCommand{}, errors.New("--timeout-ms requires a value")
			}
			if _, err := strconv.Atoi(args[i+1]); err != nil {
				return parsedCommand{}, fmt.Errorf("invalid --timeout-ms value %q", args[i+1])
			}
			hostArgs = append(hostArgs, "--timeout-ms", args[i+1])
			i++
		default:
			if val, ok := strings.CutPrefix(a, "--agent-reply="); ok {
				hostArgs = append(hostArgs, "--agent-reply", val)
				continue
			}
			if val, ok := strings.CutPrefix(a, "--timeout-ms="); ok {
				if _, err := strconv.Atoi(val); err != nil {
					return parsedCommand{}, fmt.Errorf("invalid --timeout-ms value %q", val)
				}
				hostArgs = append(hostArgs, "--timeout-ms", val)
				continue
			}
			if strings.HasPrefix(a, "-") {
				return parsedCommand{}, fmt.Errorf("unsupported flag %q for poll", a)
			}
			if fileArg != "" {
				return parsedCommand{}, errors.New("expected a single HTML file path")
			}
			fileArg = a
		}
	}
	hostFile, err := mapArtifactFile(fileArg, cwd, sandboxArtDir, hostArtifactDir)
	if err != nil {
		return parsedCommand{}, err
	}
	finalArgs := append([]string{"poll", hostFile}, hostArgs[1:]...)
	stdin := ""
	if useStdin {
		stdin = replyStdin
	}
	return parsedCommand{
		kind:       "poll",
		hostArgs:   finalArgs,
		needsSync:  true,
		longLived:  true,
		hostFile:   hostFile,
		sandboxDir: sandboxArtDir,
		replyStdin: stdin,
	}, nil
}

func validateReplyCommand(args []string, cwd, replyStdin, sandboxArtDir, hostArtifactDir string) (parsedCommand, error) {
	var fileArg string
	hostArgs := []string{"reply"}
	useStdin := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--help", "-h":
			return parsedCommand{kind: "info", hostArgs: []string{"reply", "--help"}, sandboxDir: sandboxArtDir}, nil
		case "--agent-reply":
			if i+1 >= len(args) {
				return parsedCommand{}, errors.New("--agent-reply requires a value")
			}
			hostArgs = append(hostArgs, "--agent-reply", args[i+1])
			i++
		case "--agent-reply-file":
			if i+1 >= len(args) {
				return parsedCommand{}, errors.New("--agent-reply-file requires a value")
			}
			if args[i+1] != "-" {
				return parsedCommand{}, errors.New("--agent-reply-file must be buffered by the sandbox shim")
			}
			useStdin = true
			hostArgs = append(hostArgs, "--agent-reply-file", "-")
			i++
		default:
			if val, ok := strings.CutPrefix(a, "--agent-reply="); ok {
				hostArgs = append(hostArgs, "--agent-reply", val)
				continue
			}
			if strings.HasPrefix(a, "-") {
				return parsedCommand{}, fmt.Errorf("unsupported flag %q for reply", a)
			}
			if fileArg != "" {
				return parsedCommand{}, errors.New("expected a single HTML file path")
			}
			fileArg = a
		}
	}
	hostFile, err := mapArtifactFile(fileArg, cwd, sandboxArtDir, hostArtifactDir)
	if err != nil {
		return parsedCommand{}, err
	}
	finalArgs := append([]string{"reply", hostFile}, hostArgs[1:]...)
	stdin := ""
	if useStdin {
		stdin = replyStdin
	}
	return parsedCommand{
		kind:       "reply",
		hostArgs:   finalArgs,
		needsSync:  true,
		hostFile:   hostFile,
		sandboxDir: sandboxArtDir,
		replyStdin: stdin,
	}, nil
}

func validateEndCommand(args []string, cwd, sandboxArtDir, hostArtifactDir string) (parsedCommand, error) {
	var fileArg string
	for _, a := range args {
		switch a {
		case "--help", "-h":
			return parsedCommand{kind: "info", hostArgs: []string{"end", "--help"}, sandboxDir: sandboxArtDir}, nil
		default:
			if strings.HasPrefix(a, "-") {
				return parsedCommand{}, fmt.Errorf("unsupported flag %q for end", a)
			}
			if fileArg != "" {
				return parsedCommand{}, errors.New("expected a single HTML file path")
			}
			fileArg = a
		}
	}
	hostFile, err := mapArtifactFile(fileArg, cwd, sandboxArtDir, hostArtifactDir)
	if err != nil {
		return parsedCommand{}, err
	}
	return parsedCommand{
		kind:       "end",
		hostArgs:   []string{"end", hostFile},
		hostFile:   hostFile,
		sandboxDir: sandboxArtDir,
	}, nil
}

func mapArtifactFile(fileArg, cwd, sandboxArtDir, hostArtifactDir string) (string, error) {
	if strings.TrimSpace(fileArg) == "" {
		return "", errors.New("missing HTML artifact file path")
	}
	resolved := fileArg
	if !strings.HasPrefix(resolved, "/") {
		if !strings.HasPrefix(cwd, "/") {
			return "", fmt.Errorf("save HTML artifacts inside $DISPATCH_ARTIFACT_DIR (%s)", sandboxArtDir)
		}
		resolved = path.Join(cwd, resolved)
	}
	resolved = path.Clean(resolved)
	prefix := strings.TrimRight(path.Clean(sandboxArtDir), "/") + "/"
	if !strings.HasPrefix(resolved, prefix) {
		return "", fmt.Errorf("in a sandbox, save HTML artifacts inside $DISPATCH_ARTIFACT_DIR (%s)", sandboxArtDir)
	}
	rel := strings.TrimPrefix(resolved, prefix)
	if rel == "" || strings.ContainsAny(rel, "/\\") || strings.HasPrefix(rel, ".") {
		return "", fmt.Errorf("artifact %q must be a plain HTML file directly inside $DISPATCH_ARTIFACT_DIR", fileArg)
	}
	if strings.ContainsFunc(rel, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", fmt.Errorf("artifact %q contains invalid characters", fileArg)
	}
	ext := strings.ToLower(path.Ext(rel))
	if ext != ".html" && ext != ".htm" {
		return "", fmt.Errorf("artifact %q must be an .html or .htm file", rel)
	}
	return filepath.Join(hostArtifactDir, rel), nil
}

type inboxBatchItem struct {
	rel      string
	file     sandbox.File
	tarSize  int64
	rewrites []pathRewrite
}

func forwardStateFiles(ctx context.Context, stdout, stateDir, sandboxHome string, copyIn func(context.Context, map[string]sandbox.File) error) string {
	if stateDir == "" || sandboxHome == "" {
		return stdout
	}
	cleanState := filepath.Clean(stateDir)
	realState := cleanState
	if resolved, err := filepath.EvalSymlinks(cleanState); err == nil {
		realState = resolved
	}
	if !strings.Contains(stdout, cleanState) && !strings.Contains(stdout, realState) {
		return stdout
	}
	prefixes := stateDirPrefixes(cleanState, realState)
	items := make([]*inboxBatchItem, 0, maxInboxFiles)
	byRel := map[string]*inboxBatchItem{}
	seenCandidate := map[string]bool{}
	var totalBytes int64
	for _, match := range statePathToken.FindAllString(stdout, -1) {
		candidate := extractStatePath(match, prefixes)
		if candidate == "" {
			continue
		}
		if seenCandidate[candidate] {
			continue
		}
		realPath, err := filepath.EvalSymlinks(candidate)
		if err != nil || !strings.HasPrefix(realPath, realState+string(filepath.Separator)) {
			continue
		}
		sum := sha256.Sum256([]byte(realPath))
		safeBase := sanitizeInboxName(filepath.Base(realPath))
		relName := hex.EncodeToString(sum[:6]) + "-" + safeBase
		relPath := path.Join(sandboxInboxRelDir, relName)
		sandboxTarget := path.Join(sandboxHome, sandboxInboxRelDir, relName)
		if existing, ok := byRel[relPath]; ok {
			seenCandidate[candidate] = true
			existing.rewrites = append(existing.rewrites, pathRewrite{from: candidate, to: sandboxTarget})
			continue
		}
		if len(items) >= maxInboxFiles {
			continue
		}
		info, err := os.Stat(realPath)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxInboxFileBytes || totalBytes+info.Size() > maxInboxTotalBytes {
			continue
		}
		data, err := os.ReadFile(realPath)
		if err != nil || int64(len(data)) > maxInboxFileBytes || totalBytes+int64(len(data)) > maxInboxTotalBytes {
			continue
		}
		totalBytes += int64(len(data))
		tarSize := int64(2048) + ((int64(len(data)) + 511) &^ 511)
		item := &inboxBatchItem{
			rel:      relPath,
			file:     sandbox.File{Data: data, Mode: 0o644},
			tarSize:  tarSize,
			rewrites: []pathRewrite{{from: candidate, to: sandboxTarget}},
		}
		seenCandidate[candidate] = true
		byRel[relPath] = item
		items = append(items, item)
	}
	if len(items) == 0 {
		return stdout
	}
	var applied []pathRewrite
	for i := 0; i < len(items); {
		batch := map[string]sandbox.File{}
		var batchRewrites []pathRewrite
		var batchBytes int64 = 1024
		for i < len(items) {
			item := items[i]
			if len(batch) > 0 && batchBytes+item.tarSize > maxInboxBatchBytes {
				break
			}
			batch[item.rel] = item.file
			batchBytes += item.tarSize
			batchRewrites = append(batchRewrites, item.rewrites...)
			i++
		}
		if err := copyIn(ctx, batch); err != nil {
			break
		}
		applied = append(applied, batchRewrites...)
	}
	return replaceLongestFirst(stdout, applied)
}

func stateDirPrefixes(cleanState, realState string) []string {
	sep := string(filepath.Separator)
	cleanPrefix := cleanState + sep
	if realState == "" || realState == cleanState {
		return []string{cleanPrefix}
	}
	realPrefix := realState + sep
	if len(realPrefix) >= len(cleanPrefix) {
		return []string{realPrefix, cleanPrefix}
	}
	return []string{cleanPrefix, realPrefix}
}

func extractStatePath(token string, prefixes []string) string {
	bestIdx := -1
	for _, prefix := range prefixes {
		idx := strings.Index(token, prefix)
		if idx >= 0 && (bestIdx < 0 || idx < bestIdx) {
			bestIdx = idx
		}
	}
	if bestIdx < 0 {
		return ""
	}
	return strings.TrimRight(token[bestIdx:], ",.;:)]}`")
}

func sanitizeInboxName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	res := strings.TrimLeft(b.String(), ".")
	if res == "" {
		return "file.bin"
	}
	if len(res) > 80 {
		res = res[len(res)-80:]
	}
	return res
}
