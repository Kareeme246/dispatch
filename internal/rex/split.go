package rex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type SplitBlockOptions struct {
	RexHost       string
	AnchorBlockID string
	SessionID     string
	Direction     string
	Cwd           string
	Label         string
	KeepOpen      bool
	Focus         bool
	Command       []string
}

type splitBlockEntry struct {
	BlockID string `json:"block_id"`
	ID      string `json:"id"`
}

type splitBlockResponse struct {
	BlockID string           `json:"block_id"`
	ID      string           `json:"id"`
	Block   *splitBlockEntry `json:"block"`
}

func (c *Client) SplitBlock(ctx context.Context, opts SplitBlockOptions) (string, error) {
	dir := strings.ToLower(strings.TrimSpace(opts.Direction))
	if dir == "" {
		dir = "right"
	}
	args := []string{"split", "--split=" + dir}
	if anchor := strings.TrimSpace(opts.AnchorBlockID); anchor != "" {
		args = append(args, "-b", anchor)
	}
	if sessionID := strings.TrimSpace(opts.SessionID); sessionID != "" {
		args = append(args, "-s", sessionID)
	}
	if cwd := strings.TrimSpace(opts.Cwd); cwd != "" {
		args = append(args, "-c", cwd)
	}
	if label := strings.TrimSpace(opts.Label); label != "" {
		args = append(args, "--label", label)
	}
	if opts.KeepOpen {
		args = append(args, "--keep-open")
	}
	if !opts.Focus {
		args = append(args, "--focus=false")
	}
	args = append(args, "--json")
	if len(opts.Command) > 0 {
		args = append(args, "--")
		args = append(args, opts.Command...)
	}

	stdout, err := c.run(ctx, opts.RexHost, args...)
	if err != nil {
		return "", err
	}
	var resp splitBlockResponse
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return "", fmt.Errorf("parse rex split json: %w", err)
	}
	blockID := parseSplitBlockID(resp)
	if blockID == "" {
		return "", fmt.Errorf("rex split returned empty block_id")
	}
	return blockID, nil
}

func parseSplitBlockID(resp splitBlockResponse) string {
	if id := strings.TrimSpace(resp.BlockID); id != "" {
		return id
	}
	if id := strings.TrimSpace(resp.ID); id != "" {
		return id
	}
	if resp.Block != nil {
		if id := strings.TrimSpace(resp.Block.BlockID); id != "" {
			return id
		}
		if id := strings.TrimSpace(resp.Block.ID); id != "" {
			return id
		}
	}
	return ""
}
