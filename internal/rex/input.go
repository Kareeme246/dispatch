package rex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const liveScreenArgs = `{"format":"text","area":{"from":{"tag":"active","x":0,"y":0}},"trim":true}`

func (c *Client) CaptureScreen(ctx context.Context, rexHost, blockID string) (string, error) {
	blockID = strings.TrimSpace(blockID)
	if blockID == "" {
		return "", fmt.Errorf("block id is required")
	}
	capCtx, cancel := withProbeTimeout(ctx, defaultProbeTimeout)
	defer cancel()
	stdout, err := c.run(capCtx, rexHost, "block", "call", "-b", blockID, "format", liveScreenArgs)
	if err != nil {
		return "", err
	}
	var resp struct {
		Content *string `json:"content"`
	}
	if err := json.Unmarshal(stdout, &resp); err != nil {
		return "", fmt.Errorf("parse rex format json: %w", err)
	}
	if resp.Content == nil {
		return "", fmt.Errorf("rex format returned no screen content")
	}
	return *resp.Content, nil
}

func (c *Client) SendKeys(ctx context.Context, rexHost, blockID string, keys []string) error {
	blockID = strings.TrimSpace(blockID)
	if blockID == "" || len(keys) == 0 {
		return fmt.Errorf("block id and keys are required")
	}
	actCtx, cancel := withProbeTimeout(ctx, defaultActionTimeout)
	defer cancel()
	_, err := c.run(actCtx, rexHost, append([]string{"send-key", "-b", blockID}, keys...)...)
	return err
}

func (c *Client) SubmitText(ctx context.Context, rexHost, blockID, text string) error {
	blockID = strings.TrimSpace(blockID)
	if blockID == "" || strings.TrimSpace(text) == "" {
		return fmt.Errorf("block id and text are required")
	}
	actCtx, cancel := withProbeTimeout(ctx, defaultActionTimeout)
	defer cancel()
	args := c.buildArgs(rexHost, "send", "--submit", "-b", blockID, "--")
	_, err := c.runShownAs(actCtx, strings.Join(args, " ")+" TEXT", append(args, text))
	return err
}
