package wrapper

import (
	"time"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
)

func claudeInterruptPhases(command agentproto.Command, frames [][]byte) []runtimeCommandPhase {
	phases := make([]runtimeCommandPhase, 0, len(frames))
	for _, frame := range frames {
		problem := agentproto.ErrorInfo{
			Code: "claude_stop_rejected", Layer: "wrapper", Stage: "command_response",
			Operation: string(command.Kind), Message: "Claude 拒绝停止当前任务；请重试停止或解除接管。",
			SurfaceSessionID: command.Origin.Surface, CommandID: command.CommandID,
			ThreadID: command.Target.ThreadID, TurnID: command.Target.TurnID,
		}
		timeout := problem
		timeout.Code = "claude_stop_response_timeout"
		timeout.Message = "等待 Claude 确认停止任务超时；请重试停止或解除接管。"
		phases = append(phases, runtimeCommandPhase{
			OutboundToChild: [][]byte{frame},
			ResponseGate: &runtimeCommandResponseGate{
				RequestID: lookupStringFromRawFrame(frame, "request_id"), RejectProblem: problem,
				Timeout: 10 * time.Second, TimeoutProblem: timeout, SuppressFrame: true,
			},
		})
	}
	return phases
}
