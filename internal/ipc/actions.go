package ipc

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Kareeme246/dispatch/internal/model"
)

const unknownRunAction = "unknown run action"

type RunActionParams struct {
	ID          string              `json:"id"`
	Kind        model.RunActionKind `json:"kind"`
	PromptHash  string              `json:"prompt_hash,omitempty"`
	Text        string              `json:"text,omitempty"`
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
	if params.Kind == model.ActionSend && IsUnknownRunAction(err) {
		err = errors.New("the running dispatch daemon is too old to send messages. Nothing was sent; run 'dispatch daemon stop', then 'dispatch daemon start'")
	}
	return out, err
}

func UnknownRunAction(kind model.RunActionKind) error {
	return fmt.Errorf("%s %q", unknownRunAction, kind)
}

func IsUnknownRunAction(err error) bool {
	var remote *RemoteError
	return errors.As(err, &remote) && strings.HasPrefix(remote.Message, unknownRunAction)
}

func (c *Client) ForwardRun(ctx context.Context, params ForwardRunParams) (ForwardRunResult, error) {
	var out ForwardRunResult
	ctx, cancel := withDefaultTimeout(ctx, runActionTimeout)
	defer cancel()
	err := c.call(ctx, "run.forward", params, &out)
	return out, err
}
