package codex

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/jsonrpcutil"
)

func (t *Translator) translateConversationResponse(command agentproto.Command) ([][]byte, error) {
	thread := strings.TrimSpace(command.Target.ThreadID)
	if thread == "" {
		return nil, fmt.Errorf("conversation response requires target thread")
	}
	hasText := false
	for _, input := range command.Prompt.Inputs {
		if input.Type == agentproto.InputText && strings.TrimSpace(input.Text) != "" {
			hasText = true
		}
	}
	if !hasText {
		return nil, fmt.Errorf("conversation response requires nonempty text")
	}
	if strings.TrimSpace(command.Request.RequestID) == "" {
		return nil, fmt.Errorf("conversation response requires request id")
	}
	var raw []byte
	var id string
	var err error
	activeTurn := strings.TrimSpace(t.activeTurnByThread[thread])
	if command.Kind == agentproto.CommandPromptSend && activeTurn != "" {
		return nil, fmt.Errorf("thread became active before question response; retry response")
	}
	if command.Kind == agentproto.CommandRequestRespond && (activeTurn == "" || command.Target.TurnID != activeTurn) {
		return nil, fmt.Errorf("question response turn changed; retry response")
	}
	if command.Kind == agentproto.CommandPromptSend {
		frames, err := t.translatePromptSend(command)
		if err == nil && len(frames) == 1 {
			var rpc map[string]any
			if json.Unmarshal(frames[0], &rpc) == nil && rpc["method"] == "thread/resume" {
				t.trackConversationResponse(fmt.Sprint(rpc["id"]), command)
			}
		}
		return frames, err
	}
	id = t.NextRequest("question-steer")
	raw, err = json.Marshal(map[string]any{"id": id, "method": "turn/steer", "params": map[string]any{"threadId": thread, "expectedTurnId": activeTurn, "input": t.buildInputs(command.Prompt.Inputs)}})
	raw = append(raw, '\n')
	if err != nil {
		return nil, err
	}
	t.trackConversationResponse(id, command)
	return [][]byte{raw}, nil
}

func (t *Translator) trackConversationResponse(id string, command agentproto.Command) {
	if t.pendingConversationResponses == nil {
		t.pendingConversationResponses = map[string]agentproto.Command{}
	}
	t.pendingConversationResponses[id] = command
}

func (t *Translator) observeConversationResponse(id string, message map[string]any) (Result, bool) {
	command, ok := t.pendingConversationResponses[id]
	if !ok {
		return Result{}, false
	}
	delete(t.pendingConversationResponses, id)
	_, resuming := t.pendingThreadResume[id]
	if resuming && jsonrpcutil.ExtractErrorMessage(message) == "" {
		return Result{}, false // Normal resume handling starts and tracks the turn.
	}
	if resuming {
		delete(t.pendingThreadResume, id)
	}
	_, started := t.pendingSuppressedResponse[id]
	delete(t.pendingSuppressedResponse, id)
	if problem := jsonrpcutil.ExtractErrorMessage(message); problem != "" {
		if started {
			delete(t.pendingRemoteTurnByThread, command.Target.ThreadID)
		}
		return Result{Suppress: true, Events: []agentproto.Event{agentproto.NewSystemErrorEvent(agentproto.ErrorInfo{
			Code: "question_response_failed", Layer: "server", Stage: "command_response",
			Operation: string(command.Kind), Message: "Codex rejected the question response; retry the response.",
			Details: problem, CommandID: command.CommandID, ThreadID: command.Target.ThreadID,
			SurfaceSessionID: choose(command.Origin.Surface, command.Origin.ChatID),
		})}}, true
	}
	return Result{Suppress: true, Events: []agentproto.Event{{Kind: agentproto.EventRequestResolved, ThreadID: command.Target.ThreadID, RequestID: command.Request.RequestID}}}, true
}
