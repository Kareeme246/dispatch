package rex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/execx"
	"github.com/Kareeme246/dispatch/internal/model"
)

type TailscaleInfo struct {
	State   string `json:"state"`
	DNSName string `json:"dns_name"`
}

type WhoAmI struct {
	SessionID string        `json:"session_id"`
	WindowID  string        `json:"window_id"`
	BlockID   string        `json:"block_id"`
	HostID    string        `json:"host_id"`
	Tailscale TailscaleInfo `json:"tailscale"`
}

type RemoteHost struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Endpoints []string `json:"endpoints"`
}

type Client struct {
	runner execx.Runner
	binary string
}

func NewClient(runner execx.Runner) *Client {
	if runner == nil {
		runner = execx.NewOSRunner()
	}
	return &Client{
		runner: runner,
		binary: "rex",
	}
}

func (c *Client) Available() bool {
	_, err := c.runner.LookPath(c.binary)
	return err == nil
}

func (c *Client) buildArgs(rexHost string, args ...string) []string {
	host := strings.TrimSpace(rexHost)
	if host == "" || strings.EqualFold(host, "local") {
		return args
	}
	out := make([]string, 0, len(args)+2)
	out = append(out, "-S", host)
	out = append(out, args...)
	return out
}

var ambientRexVars = []string{"REX_BLOCK"}

func (c *Client) run(ctx context.Context, rexHost string, args ...string) ([]byte, error) {
	fullArgs := c.buildArgs(rexHost, args...)
	var stdout, stderr []byte
	var err error
	if er, ok := c.runner.(execx.EnvRunner); ok {
		stdout, stderr, err = er.RunWithoutEnv(ctx, "", ambientRexVars, c.binary, fullArgs...)
	} else {
		stdout, stderr, err = c.runner.Run(ctx, "", c.binary, fullArgs...)
	}
	if err != nil {
		errText := strings.TrimSpace(string(stderr))
		if errText != "" {
			return stdout, fmt.Errorf("rex %s failed: %w: %s", strings.Join(fullArgs, " "), err, errText)
		}
		return stdout, fmt.Errorf("rex %s failed: %w", strings.Join(fullArgs, " "), err)
	}
	return stdout, nil
}

func (c *Client) WhoAmI(ctx context.Context) (WhoAmI, error) {
	stdout, err := c.run(ctx, "", "whoami", "--json")
	if err != nil {
		return WhoAmI{}, err
	}
	var out WhoAmI
	if err := json.Unmarshal(stdout, &out); err != nil {
		return WhoAmI{}, fmt.Errorf("parse rex whoami json: %w", err)
	}
	return out, nil
}

type hostEntry struct {
	Host      *RemoteHost `json:"host"`
	ID        string      `json:"id"`
	Label     string      `json:"label"`
	Endpoints []string    `json:"endpoints"`
}

type hostsResponse struct {
	Hosts []hostEntry `json:"hosts"`
}

func (c *Client) Hosts(ctx context.Context) ([]RemoteHost, error) {
	stdout, err := c.run(ctx, "", "hosts", "--json")
	if err != nil {
		return nil, err
	}
	var direct []RemoteHost
	if err := json.Unmarshal(stdout, &direct); err == nil {
		return direct, nil
	}
	var resp hostsResponse
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return nil, fmt.Errorf("parse rex hosts json: %w", err)
	}
	out := make([]RemoteHost, 0, len(resp.Hosts))
	for _, entry := range resp.Hosts {
		if entry.Host != nil {
			out = append(out, *entry.Host)
			continue
		}
		out = append(out, RemoteHost{
			ID:        entry.ID,
			Label:     entry.Label,
			Endpoints: entry.Endpoints,
		})
	}
	return out, nil
}

type sessionEntry struct {
	SessionID string `json:"session_id"`
	ID        string `json:"id"`
	Label     string `json:"label"`
	Name      string `json:"name"`
}

type sessionListResponse struct {
	Sessions []sessionEntry `json:"sessions"`
}

type sessionNewResponse struct {
	SessionID string        `json:"session_id"`
	ID        string        `json:"id"`
	Session   *sessionEntry `json:"session"`
}

func (c *Client) EnsureProjectSession(ctx context.Context, rexHost, projectName, cwd string) (string, error) {
	sessionName := "dispatch-" + strings.TrimSpace(projectName)
	stdout, err := c.run(ctx, rexHost, "ls", "--json")
	if err != nil {
		return "", err
	}
	sessions, err := parseSessionList(stdout)
	if err != nil {
		return "", fmt.Errorf("parse rex ls json: %w", err)
	}
	for _, s := range sessions {
		label := s.Label
		if label == "" {
			label = s.Name
		}
		if label == sessionName {
			id := s.SessionID
			if id == "" {
				id = s.ID
			}
			if id != "" {
				return id, nil
			}
		}
	}

	newArgs := []string{"new", sessionName}
	if strings.TrimSpace(cwd) != "" {
		newArgs = append(newArgs, "-c", cwd)
	}
	newArgs = append(newArgs, "--window", "overview", "--json")

	created, err := c.run(ctx, rexHost, newArgs...)
	if err != nil {
		return "", err
	}
	var resp sessionNewResponse
	if err := json.Unmarshal(created, &resp); err != nil {
		return "", fmt.Errorf("parse rex new json: %w", err)
	}
	sessionID := resp.SessionID
	if sessionID == "" {
		sessionID = resp.ID
	}
	if sessionID == "" && resp.Session != nil {
		sessionID = resp.Session.SessionID
		if sessionID == "" {
			sessionID = resp.Session.ID
		}
	}
	if sessionID == "" {
		return "", fmt.Errorf("rex new returned empty session_id")
	}
	return sessionID, nil
}

func parseSessionList(data []byte) ([]sessionEntry, error) {
	var direct []sessionEntry
	if err := json.Unmarshal(data, &direct); err == nil {
		return direct, nil
	}
	var resp sessionListResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, err
	}
	return resp.Sessions, nil
}

type windowNewResponse struct {
	WindowID string   `json:"window_id"`
	ID       string   `json:"id"`
	BlockIDs []string `json:"block_ids"`
	BlockID  string   `json:"block_id"`
}

func (c *Client) OpenAgentWindow(ctx context.Context, rexHost, sessionID, windowName, cwd string, command []string) (string, string, error) {
	args := []string{"window", "new", windowName, "-s", sessionID}
	if strings.TrimSpace(cwd) != "" {
		args = append(args, "-c", cwd)
	}
	args = append(args, "--focus=false", "--json")
	if len(command) > 0 {
		args = append(args, "--")
		args = append(args, command...)
	}

	stdout, err := c.run(ctx, rexHost, args...)
	if err != nil {
		return "", "", err
	}
	var resp windowNewResponse
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return "", "", fmt.Errorf("parse rex window new json: %w", err)
	}
	windowID := resp.WindowID
	if windowID == "" {
		windowID = resp.ID
	}
	blockID := resp.BlockID
	if len(resp.BlockIDs) > 0 && resp.BlockIDs[0] != "" {
		blockID = resp.BlockIDs[0]
	}
	if windowID == "" || blockID == "" {
		return "", "", fmt.Errorf("rex window new missing window_id or block_id")
	}
	return windowID, blockID, nil
}

type programStatusRecord struct {
	State        string `json:"state"`
	BlockedOn    string `json:"blocked_on"`
	App          string `json:"app"`
	EffectiveApp string `json:"effective_app"`
	Msg          string `json:"msg"`
	UpdatedAt    string `json:"updated_at"`
}

type programStatusResponse struct {
	Records []programStatusRecord `json:"records"`
}

type processExit struct {
	Code     *int   `json:"code"`
	ExitCode *int   `json:"exit_code"`
	Status   *int   `json:"status"`
	Signal   string `json:"signal"`
}

type processInfo struct {
	Name string `json:"name"`
}

type processResponse struct {
	Running    *bool           `json:"running"`
	LastExit   json.RawMessage `json:"last_exit"`
	Child      json.RawMessage `json:"child"`
	Foreground *processInfo    `json:"foreground"`
}

func (c *Client) ProgramStatus(ctx context.Context, rexHost, blockID string) (model.RunStatus, string, string, error) {
	stdout, err := c.run(ctx, rexHost, "block", "call", "-b", blockID, "program_status")
	if err != nil {
		return "", "", "", err
	}
	var resp programStatusResponse
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return "", "", "", fmt.Errorf("parse rex program_status json: %w", err)
	}
	if len(resp.Records) > 0 {
		rec := selectLatestRecord(resp.Records)
		app := rec.App
		if app == "" {
			app = rec.EffectiveApp
		}
		status, fallbackMsg := mapProgramState(rec.State, rec.BlockedOn)
		msg := strings.TrimSpace(rec.Msg)
		if msg == "" {
			msg = fallbackMsg
		}
		return status, msg, app, nil
	}

	procOut, err := c.run(ctx, rexHost, "block", "call", "-b", blockID, "process")
	if err != nil {
		return "", "", "", err
	}
	var proc processResponse
	if err := json.Unmarshal(procOut, &proc); err != nil {
		return "", "", "", fmt.Errorf("parse rex process json: %w", err)
	}
	app := ""
	if proc.Foreground != nil {
		app = proc.Foreground.Name
	}
	exitCode, hasExit := parseExitCode(proc.LastExit)

	if proc.Running != nil {
		if !*proc.Running {
			if hasExit && exitCode != 0 {
				return model.RunFailed, fmt.Sprintf("process exited with code %d", exitCode), app, nil
			}
			return model.RunFinished, "process exited", app, nil
		}
		return model.RunWorking, "", app, nil
	}

	if hasExit && isJSONNullOrEmpty(proc.Child) {
		if exitCode != 0 {
			return model.RunFailed, fmt.Sprintf("process exited with code %d", exitCode), app, nil
		}
		return model.RunFinished, "process exited", app, nil
	}

	return model.RunWorking, "", app, nil
}

func selectLatestRecord(records []programStatusRecord) programStatusRecord {
	best := records[len(records)-1]
	for _, r := range records {
		if r.UpdatedAt != "" && best.UpdatedAt != "" && r.UpdatedAt > best.UpdatedAt {
			best = r
		}
	}
	return best
}

func mapProgramState(state string, blockedOn string) (model.RunStatus, string) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "working":
		return model.RunWorking, ""
	case "blocked":
		switch strings.ToLower(strings.TrimSpace(blockedOn)) {
		case "permission":
			return model.RunBlocked, "waiting for permission"
		case "question":
			return model.RunBlocked, "waiting for your answer"
		case "auth":
			return model.RunBlocked, "waiting for credentials"
		default:
			return model.RunBlocked, "waiting for you"
		}
	case "error":
		return model.RunBlocked, "agent reported an error"
	case "done":
		return model.RunIdle, "done, waiting for you"
	case "finished":
		return model.RunFinished, ""
	case "failed":
		return model.RunFailed, ""
	default:
		return model.RunIdle, ""
	}
}

func parseExitCode(raw json.RawMessage) (int, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	var code int
	if err := json.Unmarshal(raw, &code); err == nil {
		return code, true
	}
	var exitObj processExit
	if err := json.Unmarshal(raw, &exitObj); err == nil {
		if exitObj.Code != nil {
			return *exitObj.Code, true
		}
		if exitObj.ExitCode != nil {
			return *exitObj.ExitCode, true
		}
		if exitObj.Status != nil {
			return *exitObj.Status, true
		}
		if exitObj.Signal != "" {
			return 1, true
		}
	}
	return 0, false
}

func isJSONNullOrEmpty(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed == "" || trimmed == "null"
}

type clientInfo struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Label string `json:"label"`
}

type clientEntry struct {
	ClientID        string      `json:"client_id"`
	ID              string      `json:"id"`
	ConnectionState string      `json:"connection_state"`
	Info            *clientInfo `json:"info"`
	SessionIDs      []string    `json:"session_ids"`
}

type clientListResponse struct {
	Clients []clientEntry `json:"clients"`
}

type FocusTarget struct {
	RexHost     string
	SessionID   string
	WindowID    string
	BlockID     string
	ViewerBlock string
}

type FocusResult struct {
	SessionID string
	WindowID  string
}

func (c *Client) FocusRun(ctx context.Context, t FocusTarget) (FocusResult, error) {
	sessionID := strings.TrimSpace(t.SessionID)
	windowID := strings.TrimSpace(t.WindowID)
	blockID := strings.TrimSpace(t.BlockID)

	if blockID != "" {
		loc, err := c.locateBlock(ctx, t.RexHost, blockID)
		if err == nil {
			if loc.SessionID != sessionID {
				sessionID = loc.SessionID
				windowID = strings.TrimSpace(loc.Block.WindowID)
			} else if w := strings.TrimSpace(loc.Block.WindowID); w != "" {
				windowID = w
			}
		} else if isBlockNotFound(err, nil) || sessionID == "" {
			return FocusResult{}, err
		}
	}
	if sessionID == "" {
		return FocusResult{}, fmt.Errorf("rex session id is required")
	}

	selectErr := c.selectInApp(ctx, t.RexHost, sessionID, windowID, blockID)
	if selectErr == nil {
		return FocusResult{SessionID: sessionID, WindowID: windowID}, nil
	}
	if c.focusSameSession(ctx, t.RexHost, sessionID, windowID, blockID, t.ViewerBlock) {
		return FocusResult{SessionID: sessionID, WindowID: windowID}, nil
	}
	return FocusResult{}, selectErr
}

type blockLocation struct {
	SessionID string `json:"session_id"`
	Block     struct {
		WindowID string `json:"window_id"`
	} `json:"block"`
}

func (c *Client) locateBlock(ctx context.Context, rexHost, blockID string) (blockLocation, error) {
	stdout, err := c.run(ctx, rexHost, "block", "inspect", blockID, "--json")
	if err != nil {
		return blockLocation{}, err
	}
	var loc blockLocation
	if err := json.Unmarshal(stdout, &loc); err != nil {
		return blockLocation{}, fmt.Errorf("parse rex block inspect json: %w", err)
	}
	if loc.SessionID == "" {
		return blockLocation{}, fmt.Errorf("rex block inspect %s returned no session", blockID)
	}
	return loc, nil
}

func (c *Client) focusSameSession(ctx context.Context, rexHost, sessionID, windowID, blockID, viewerBlock string) bool {
	if !isLocalRexHost(rexHost) || strings.TrimSpace(viewerBlock) == "" {
		return false
	}
	viewer, err := c.locateBlock(ctx, rexHost, strings.TrimSpace(viewerBlock))
	if err != nil || viewer.SessionID != sessionID {
		return false
	}
	if windowID != "" {
		if _, err := c.run(ctx, rexHost, "window", "focus", windowID, "-s", sessionID); err != nil {
			return false
		}
		if blockID != "" {
			_, _ = c.run(ctx, rexHost, "focus", "-s", sessionID, blockID)
		}
		return true
	}
	if blockID != "" {
		_, err := c.run(ctx, rexHost, "focus", "-s", sessionID, blockID)
		return err == nil
	}
	return false
}

func (c *Client) selectInApp(ctx context.Context, rexHost, sessionID, windowID, blockID string) error {
	stdout, err := c.run(ctx, rexHost, "client", "ls", "--json")
	if err != nil {
		return err
	}
	clients, err := parseClientList(stdout)
	if err != nil {
		return err
	}
	var viewerLabels map[string]bool
	if !isLocalRexHost(rexHost) {
		viewerLabels = c.localAppLabels(ctx)
	}
	candidates := rankFocusClients(clients, sessionID, viewerLabels)
	if len(candidates) == 0 {
		return fmt.Errorf("no Rex app is connected to %s", rexHostDisplay(rexHost))
	}

	selectArgs := []string{"do", "session.select", "session_id=" + sessionID}
	if w := strings.TrimSpace(windowID); w != "" {
		selectArgs = append(selectArgs, "window_id="+w)
	}
	focusBlock := func() {
		if target := strings.TrimSpace(blockID); target != "" {
			_, _ = c.run(ctx, rexHost, "focus", "-s", sessionID, target)
		}
	}
	failures := make([]string, 0, len(candidates))
	allRefusedRemoteControl := true
	for _, cl := range candidates {
		args := append([]string{"-C", cl.pickID()}, selectArgs...)
		if _, err := c.run(ctx, rexHost, args...); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", cl.displayName(), err))
			allRefusedRemoteControl = allRefusedRemoteControl && isRemoteControlRefusal(err)
			continue
		}
		focusBlock()
		return nil
	}
	focusBlock()
	if allRefusedRemoteControl {
		where := "on " + candidates[0].displayName()
		if viewerLabels[strings.ToLower(candidates[0].label())] || isLocalRexHost(rexHost) {
			where = "on this machine"
		}
		return fmt.Errorf("remote control is off in Rex.app %s, so dispatch cannot jump to the agent on %s. Turn on Remote Control in Rex.app Settings under General, then jump again", where, rexHostDisplay(rexHost))
	}
	return fmt.Errorf("no Rex app on %s accepted the jump: %s", rexHostDisplay(rexHost), strings.Join(failures, "; "))
}

func isRemoteControlRefusal(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not accepting actions") || strings.Contains(msg, "remote control")
}

func (c *Client) localAppLabels(ctx context.Context) map[string]bool {
	stdout, err := c.run(ctx, "", "client", "ls", "--json")
	if err != nil {
		return nil
	}
	clients, err := parseClientList(stdout)
	if err != nil {
		return nil
	}
	labels := make(map[string]bool)
	for _, cl := range clients {
		if cl.isConnected() && cl.isApp() && cl.label() != "" {
			labels[strings.ToLower(cl.label())] = true
		}
	}
	return labels
}

func rankFocusClients(clients []clientEntry, sessionID string, viewerLabels map[string]bool) []clientEntry {
	var viewer, attached, otherApps, unknown []clientEntry
	for _, cl := range clients {
		if !cl.isConnected() || cl.pickID() == "" {
			continue
		}
		switch {
		case cl.isApp() && viewerLabels[strings.ToLower(cl.label())]:
			viewer = append(viewer, cl)
		case cl.isApp() && cl.attachedTo(sessionID):
			attached = append(attached, cl)
		case cl.isApp():
			otherApps = append(otherApps, cl)
		case cl.Info == nil:
			unknown = append(unknown, cl)
		}
	}
	ranked := append(append(viewer, attached...), otherApps...)
	if len(ranked) == 0 {
		return unknown
	}
	return ranked
}

func parseClientList(data []byte) ([]clientEntry, error) {
	var clients []clientEntry
	if err := json.Unmarshal(data, &clients); err == nil {
		return clients, nil
	}
	var resp clientListResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parse rex client ls json: %w", err)
	}
	return resp.Clients, nil
}

func (e clientEntry) pickID() string {
	if e.ClientID != "" {
		return e.ClientID
	}
	return e.ID
}

func (e clientEntry) isConnected() bool {
	return e.ConnectionState == "" || strings.EqualFold(e.ConnectionState, "connected")
}

func (e clientEntry) isApp() bool {
	return e.Info != nil && strings.EqualFold(e.Info.Kind, "app")
}

func (e clientEntry) label() string {
	if e.Info == nil {
		return ""
	}
	return strings.TrimSpace(e.Info.Label)
}

func (e clientEntry) attachedTo(sessionID string) bool {
	for _, s := range e.SessionIDs {
		if s == sessionID {
			return true
		}
	}
	return false
}

func (e clientEntry) displayName() string {
	if l := e.label(); l != "" {
		return l
	}
	return e.pickID()
}

func isLocalRexHost(rexHost string) bool {
	h := strings.TrimSpace(rexHost)
	return h == "" || strings.EqualFold(h, "local")
}

func rexHostDisplay(rexHost string) string {
	if isLocalRexHost(rexHost) {
		return "this machine"
	}
	return strings.TrimSpace(rexHost)
}

func (c *Client) CloseBlock(ctx context.Context, rexHost, blockID string) error {
	if strings.TrimSpace(blockID) == "" {
		return nil
	}
	stdout, err := c.run(ctx, rexHost, "block", "close", blockID)
	if err != nil && isBlockNotFound(err, stdout) {
		return nil
	}
	return err
}

func (c *Client) ForwardOpen(ctx context.Context, rexHost string, target string, urlOnly bool) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", fmt.Errorf("forward target is required")
	}
	args := []string{"forward", "open"}
	if urlOnly {
		args = append(args, "--url-only")
	}
	args = append(args, target)
	stdout, err := c.run(ctx, rexHost, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(stdout)), nil
}

func (c *Client) BlockExists(ctx context.Context, rexHost, blockID string) (exists bool, unreachable bool, err error) {
	blockID = strings.TrimSpace(blockID)
	if blockID == "" {
		return false, false, fmt.Errorf("block id is required")
	}
	stdout, runErr := c.run(ctx, rexHost, "block", "inspect", blockID, "--json")
	if runErr == nil {
		return true, false, nil
	}
	if isBlockNotFound(runErr, stdout) {
		return false, false, nil
	}
	return false, true, runErr
}

func (c *Client) Capture(ctx context.Context, rexHost, blockID string) (string, error) {
	blockID = strings.TrimSpace(blockID)
	if blockID == "" {
		return "", fmt.Errorf("block id is required")
	}
	stdout, err := c.run(ctx, rexHost, "capture", "-b", blockID, "--trim")
	if err != nil {
		return "", err
	}
	return string(stdout), nil
}

func isBlockNotFound(err error, stdout []byte) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	combined := strings.ToLower(err.Error() + " " + string(stdout))
	for _, marker := range []string{
		"connection refused",
		"connection reset",
		"i/o timeout",
		"timed out",
		"timeout",
		"no route to host",
		"network is unreachable",
		"unreachable",
		"dial tcp",
		"dial unix",
		"broken pipe",
		"no such host",
		"failed to connect",
		"cannot connect",
		"server unavailable",
		"daemon not running",
	} {
		if strings.Contains(combined, marker) {
			return false
		}
	}
	for _, marker := range []string{
		"not found",
		"no such block",
		"unknown block",
		"does not exist",
		"invalid block",
	} {
		if strings.Contains(combined, marker) {
			return true
		}
	}
	return false
}
