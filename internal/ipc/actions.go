package ipc

import (
	"context"

	"github.com/Kareeme246/dispatch/internal/model"
)

type RunActionParams struct {
	ID          string              `json:"id"`
	Kind        model.RunActionKind `json:"kind"`
	PromptHash  string              `json:"prompt_hash,omitempty"`
	ViewerBlock string              `json:"viewer_block,omitempty"`
}

type RunActionResult struct {
	Run     model.Run           `json:"run"`
	Kind    model.RunActionKind `json:"kind"`
	Message string              `json:"message"`
	URL     string              `json:"url,omitempty"`
}

type ForwardRunParams struct {
	ID     string `json:"id"`
	Target string `json:"target,omitempty"`
}

type ForwardRunResult struct {
	Target string `json:"target"`
	URL    string `json:"url"`
}

func (c *Client) RunAction(ctx context.Context, params RunActionParams) (RunActionResult, error) {
	var out RunActionResult
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout)
	defer cancel()
	err := c.call(ctx, "run.act", params, &out)
	return out, err
}

func (c *Client) ForwardRun(ctx context.Context, params ForwardRunParams) (ForwardRunResult, error) {
	var out ForwardRunResult
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout)
	defer cancel()
	err := c.call(ctx, "run.forward", params, &out)
	return out, err
}
