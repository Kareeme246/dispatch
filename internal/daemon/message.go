package daemon

import (
	"context"
	"fmt"

	"github.com/Kareeme246/dispatch/internal/ipc"
	"github.com/Kareeme246/dispatch/internal/model"
	"github.com/Kareeme246/dispatch/internal/rex"
)

func (d *Daemon) sendMessage(ctx context.Context, run model.Run, raw string) (ipc.RunActionResult, error) {
	text, err := model.CleanMessage(raw)
	if err != nil {
		return ipc.RunActionResult{}, fmt.Errorf("%w. Nothing was sent", err)
	}
	rexHost := d.resolveRunRexHost(run)
	before, err := d.rex.InspectBlockState(ctx, rexHost, run.RexBlockID)
	if err != nil {
		return ipc.RunActionResult{}, fmt.Errorf("could not check the agent. Nothing was sent: %w", err)
	}
	if reason := d.sendRefusal(run, before); reason != "" {
		return ipc.RunActionResult{}, fmt.Errorf("cannot message the agent: %s. Nothing was sent", reason)
	}
	if err := d.rex.SubmitText(ctx, rexHost, run.RexBlockID, text); err != nil {
		return ipc.RunActionResult{}, fmt.Errorf("could not confirm that the message reached the agent; jump to check: %w", err)
	}
	if before.Status == model.RunWorking {
		return ipc.RunActionResult{Message: "Sent. The agent is busy and should read it after its current step or turn"}, nil
	}
	started := d.agentReaches(ctx, run, rexHost, func(state rex.BlockState) bool { return state.Status == model.RunWorking })
	if !started {
		return ipc.RunActionResult{Message: "Sent, but the agent has not started working. A slash command may have opened a menu; jump to check"}, nil
	}
	return ipc.RunActionResult{Message: "Sent, and the agent started working"}, nil
}

func (d *Daemon) sendRefusal(run model.Run, state rex.BlockState) string {
	switch {
	case state.ProcessExited:
		return "it has exited"
	case !state.Reported:
		return "it reports no status; jump to it"
	case state.Status == model.RunBlocked && state.BlockedOn == model.BlockedOnPermission:
		return "approve, deny or jump to it first"
	case state.Status == model.RunBlocked:
		return "it needs you first; jump to it"
	case state.Status == model.RunWorking && !d.harnesses.ReportsPrompts(run.Harness):
		return "a prompt may be open; wait or jump"
	case state.Status != model.RunWorking && state.Status != model.RunIdle:
		return "it is " + string(state.Status)
	default:
		return ""
	}
}
