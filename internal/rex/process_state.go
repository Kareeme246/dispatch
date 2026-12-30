package rex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Kareeme246/dispatch/internal/model"
)

const (
	defaultProbeTimeout   = 5 * time.Second
	defaultCaptureTimeout = 3 * time.Second
	defaultActionTimeout  = 10 * time.Second
	defaultLaunchTimeout  = 15 * time.Second
)

type BlockState struct {
	Status        model.RunStatus
	Message       string
	App           string
	Reported      bool
	BlockedOn     string
	RequestID     string
	ProcessExited bool
	ProcessErr    error
	ExitCode      *int
	ExitError     string
	Crashed       bool
}

func withProbeTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= d {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

func (c *Client) InspectBlockState(ctx context.Context, rexHost, blockID string) (BlockState, error) {
	probeCtx, cancel := withProbeTimeout(ctx, defaultProbeTimeout)
	defer cancel()

	stdout, err := c.run(probeCtx, rexHost, "block", "call", "-b", blockID, "program_status")
	if err != nil {
		return BlockState{}, err
	}
	var resp programStatusResponse
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return BlockState{}, fmt.Errorf("parse rex program_status json: %w", err)
	}

	var state BlockState
	hasOSC := len(resp.Records) > 0
	if hasOSC {
		rec := selectRecord(resp.Records)
		app := rec.App
		if app == "" {
			app = rec.EffectiveApp
		}
		st, fallbackMsg := mapProgramState(rec.State, rec.blockedKind())
		msg := strings.TrimSpace(rec.Msg)
		if msg == "" {
			msg = fallbackMsg
		}
		state = BlockState{
			Status:    st,
			Message:   msg,
			App:       app,
			Reported:  true,
			RequestID: rec.ID + "@" + rec.UpdatedAt,
		}
		if strings.EqualFold(strings.TrimSpace(rec.State), "blocked") {
			state.BlockedOn = rec.blockedKind()
		}
	}

	procOut, procErr := c.run(probeCtx, rexHost, "block", "call", "-b", blockID, "process")
	if procErr != nil {
		if hasOSC {
			state.ProcessErr = procErr
			return state, nil
		}
		return BlockState{}, procErr
	}

	if parsed, ok := parseProcessState(procOut); ok {
		if state.App == "" && parsed.app != "" {
			state.App = parsed.app
		}
		if parsed.exited {
			code := parsed.exitCode
			state.ProcessExited = true
			state.ExitCode = &code
			state.ExitError = parsed.exitErr
			if code != 0 || parsed.exitErr != "" {
				state.Crashed = true
				state.Status = model.RunFailed
				state.Message = formatProcessExitMessage(code, parsed.exitErr)
			} else if state.Status != model.RunFinished {
				state.Status = model.RunFinished
				state.Message = "process exited"
			}
			return state, nil
		}
		if !hasOSC {
			state.Status = model.RunWorking
		}
		return state, nil
	}

	state.ProcessErr = errors.New("rex gave no readable process state")
	if !hasOSC {
		state.Status = model.RunWorking
	}
	return state, nil
}

func (c *Client) BlockProcessAlive(ctx context.Context, rexHost, blockID string) (alive bool, exists bool, unreachable bool, err error) {
	probeCtx, cancel := withProbeTimeout(ctx, defaultProbeTimeout)
	defer cancel()

	exists, unreachable, err = c.BlockExists(probeCtx, rexHost, blockID)
	if unreachable || !exists {
		return false, exists, unreachable, err
	}

	procOut, procErr := c.run(probeCtx, rexHost, "block", "call", "-b", blockID, "process")
	if procErr != nil {
		if IsConnectivityError(procErr) {
			return false, false, true, procErr
		}
		if isBlockNotFound(procErr, procOut) {
			return false, false, false, nil
		}
		return true, true, false, nil
	}
	if parsed, ok := parseProcessState(procOut); ok && parsed.exited {
		return false, true, false, nil
	}
	return true, true, false, nil
}

func (c *Client) CaptureTail(ctx context.Context, rexHost, blockID string, maxLines int, maxBytes int) (string, string, error) {
	capCtx, cancel := withProbeTimeout(ctx, defaultCaptureTimeout)
	defer cancel()

	raw, err := c.Capture(capCtx, rexHost, blockID)
	if err != nil {
		return "", "", err
	}
	cleaned := strings.TrimRight(strings.ReplaceAll(raw, "\r\n", "\n"), "\n\t ")
	if cleaned == "" {
		return "", "", nil
	}
	lines := strings.Split(cleaned, "\n")
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	tail := strings.TrimSpace(strings.Join(lines, "\n"))
	if maxBytes > 0 && len(tail) > maxBytes {
		start := len(tail) - maxBytes
		for start < len(tail) && !utf8.RuneStart(tail[start]) {
			start++
		}
		tail = strings.TrimSpace(tail[start:])
	}
	return cleaned, tail, nil
}

type WindowMatch struct {
	WindowID string
	Blocks   []WindowBlock
}

type WindowBlock struct {
	ID    string
	Label string
}

type windowListResponse struct {
	Windows []windowListEntry `json:"windows"`
}

type windowListEntry struct {
	WindowID       string            `json:"window_id"`
	ID             string            `json:"id"`
	Label          string            `json:"label"`
	Name           string            `json:"name"`
	FocusedBlockID string            `json:"focused_block_id"`
	Layers         []windowLayerInfo `json:"layers"`
}

type windowLayerInfo struct {
	Blocks []windowBlockInfo `json:"blocks"`
}

type windowBlockInfo struct {
	BlockID string `json:"block_id"`
	ID      string `json:"id"`
	Label   string `json:"label"`
	Name    string `json:"name"`
}

func (w windowListEntry) blocks() []WindowBlock {
	var out []WindowBlock
	for _, layer := range w.Layers {
		for _, blk := range layer.Blocks {
			id := firstNonBlank(blk.BlockID, blk.ID)
			if id != "" {
				out = append(out, WindowBlock{ID: id, Label: firstNonBlank(blk.Label, blk.Name)})
			}
		}
	}
	if focused := strings.TrimSpace(w.FocusedBlockID); len(out) == 0 && focused != "" {
		out = append(out, WindowBlock{ID: focused})
	}
	return out
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (c *Client) FindWindowsByName(ctx context.Context, rexHost, sessionID, windowName string) ([]WindowMatch, error) {
	sessionID = strings.TrimSpace(sessionID)
	windowName = strings.TrimSpace(windowName)
	if sessionID == "" || windowName == "" {
		return nil, nil
	}
	probeCtx, cancel := withProbeTimeout(ctx, defaultProbeTimeout)
	defer cancel()

	stdout, runErr := c.run(probeCtx, rexHost, "window", "ls", "-s", sessionID, "--json", "--short=false")
	if runErr != nil {
		if isSessionNotFound(runErr, stdout) {
			return nil, nil
		}
		return nil, Uncertain(runErr)
	}
	trimmed := strings.TrimSpace(string(stdout))
	if trimmed == "" {
		return nil, nil
	}
	var resp windowListResponse
	if jerr := json.Unmarshal([]byte(trimmed), &resp); jerr != nil {
		var direct []windowListEntry
		if derr := json.Unmarshal([]byte(trimmed), &direct); derr != nil {
			return nil, Uncertain(fmt.Errorf("parse rex window list: %w", jerr))
		}
		resp.Windows = direct
	}
	var matches []WindowMatch
	for _, w := range resp.Windows {
		if firstNonBlank(w.Label, w.Name) != windowName {
			continue
		}
		winID := firstNonBlank(w.WindowID, w.ID)
		if blocks := w.blocks(); winID != "" && len(blocks) > 0 {
			matches = append(matches, WindowMatch{WindowID: winID, Blocks: blocks})
		}
	}
	return matches, nil
}

type parsedProcessState struct {
	exited   bool
	exitCode int
	exitErr  string
	app      string
}

func parseProcessState(raw []byte) (parsedProcessState, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return parsedProcessState{}, false
	}
	var proc processResponse
	if err := json.Unmarshal([]byte(trimmed), &proc); err != nil {
		return parsedProcessState{}, false
	}
	app := ""
	if proc.Foreground != nil {
		app = proc.Foreground.Name
	}
	exitCode, exitErr, hasExit := parseExitInfo(proc.LastExit)

	if proc.Running != nil {
		if !*proc.Running {
			return parsedProcessState{
				exited:   true,
				exitCode: exitCode,
				exitErr:  exitErr,
				app:      app,
			}, true
		}
		return parsedProcessState{exited: false, app: app}, true
	}

	if hasExit && isJSONNullOrEmpty(proc.Child) {
		return parsedProcessState{
			exited:   true,
			exitCode: exitCode,
			exitErr:  exitErr,
			app:      app,
		}, true
	}

	return parsedProcessState{exited: false, app: app}, true
}

func parseExitInfo(raw json.RawMessage) (int, string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, "", false
	}
	var code int
	if err := json.Unmarshal(raw, &code); err == nil {
		return code, "", true
	}
	var exitObj processExit
	if err := json.Unmarshal(raw, &exitObj); err == nil {
		errText := strings.TrimSpace(exitObj.Error)
		if errText == "" && strings.TrimSpace(exitObj.Signal) != "" {
			errText = "signal: " + strings.TrimSpace(exitObj.Signal)
		}
		if exitObj.Code != nil {
			return *exitObj.Code, errText, true
		}
		if exitObj.ExitCode != nil {
			return *exitObj.ExitCode, errText, true
		}
		if exitObj.Status != nil {
			return *exitObj.Status, errText, true
		}
		if errText != "" {
			return -1, errText, true
		}
	}
	return 0, "", false
}

func formatProcessExitMessage(code int, exitErr string) string {
	exitErr = strings.TrimSpace(exitErr)
	switch {
	case exitErr != "" && code < 0:
		return fmt.Sprintf("process exited (%s)", exitErr)
	case exitErr != "" && code != 0:
		if strings.Contains(strings.ToLower(exitErr), fmt.Sprintf("status %d", code)) {
			return fmt.Sprintf("process exited with code %d", code)
		}
		return fmt.Sprintf("process exited with code %d (%s)", code, exitErr)
	case code < 0:
		return "process killed by signal"
	case code != 0:
		return fmt.Sprintf("process exited with code %d", code)
	default:
		return "process exited"
	}
}

type uncertainError struct{ error }

func (e uncertainError) Unwrap() error { return e.error }

func Uncertain(err error) error {
	if err == nil {
		return nil
	}
	return uncertainError{err}
}

func IsServerDown(err error) bool {
	return err != nil && (errors.Is(err, exec.ErrNotFound) || hasConnectivityMarker(err.Error()))
}

func IsConnectivityError(err error) bool {
	var uncertain uncertainError
	return errors.As(err, &uncertain) || IsUnreachable(err)
}

func IsUnreachable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	return hasConnectivityMarker(err.Error())
}

func hasConnectivityMarker(text string) bool {
	text = strings.ToLower(text)
	for _, marker := range connectivityErrorMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

var connectivityErrorMarkers = []string{
	"connection refused",
	"connection reset",
	"connection closed by",
	"i/o timeout",
	"timed out",
	"timeout",
	"no route to host",
	"network is unreachable",
	"host is down",
	"unreachable",
	"dial tcp",
	"dial unix",
	"broken pipe",
	"no such host",
	"could not resolve hostname",
	"failed to connect",
	"cannot connect",
	"server unavailable",
	"daemon not running",
	"kex_exchange_identification",
	"ssh: connect to host",
	"operation timed out",
	"permission denied (",
	"too many authentication failures",
	"host key verification failed",
	"remote host identification has changed",
	"unexpected eof",
	"exit status 255",
}
