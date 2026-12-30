package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/Kareeme246/dispatch/internal/axi"
	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/spf13/cobra"
)

func (a *app) newRunSendCmd() *cobra.Command {
	hints := []string{
		"Run 'dispatch run send <run-id> \"text\"', or pass - to read the text from stdin",
		"Run 'dispatch run send <run-id> -- \"- text\"' when the text starts with a dash",
	}
	cmd := &cobra.Command{
		Use:     "send <run-id> <text>",
		Short:   "Send a message to an agent as if you typed it and pressed Enter",
		Example: "dispatch run send <run-id> \"also update the docs\"\ndispatch run send <run-id> - < message.txt",
		Args:    exactArgs(2, "missing required arguments <run-id> <text>", hints...),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.initRuntime(); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			id, text := strings.TrimSpace(args[0]), args[1]
			if text == "-" {
				data, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 2*model.MaxMessageBytes+1))
				if err != nil {
					return usageError(fmt.Sprintf("read the message from stdin: %v", err), hints...)
				}
				if len(data) > 2*model.MaxMessageBytes {
					return usageError(model.ErrMessageTooLong.Error()+". Nothing was sent", hints...)
				}
				text = string(data)
			}
			text, err := model.CleanMessage(text)
			if err != nil {
				return usageError(err.Error()+". Nothing was sent", hints...)
			}
			if err := a.client.EnsureRunning(ctx, a.cfg); err != nil {
				return runtimeError(err, "Run 'dispatch daemon start' to start the daemon")
			}
			res, err := a.client.RunAction(ctx, ipc.RunActionParams{ID: id, Kind: model.ActionSend, Text: text})
			if err != nil {
				return runtimeError(err,
					fmt.Sprintf("Run 'dispatch run actions %s' to see what the agent is waiting for", id),
					fmt.Sprintf("Run 'dispatch run focus %s' to write in its terminal", id),
				)
			}
			return a.writeOutput(res, axi.NewDoc().
				Object("sent", [][2]any{{"run_id", res.Run.ID}, {"result", res.Message}}).
				Help(fmt.Sprintf("Run 'dispatch run wait %s' to wait until the agent needs attention", res.Run.ID)))
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return usageError(err.Error(), hints...)
	})
	return cmd
}
