package orchestrator

import (
	"encoding/json"
	"testing"

	"github.com/kxn/codex-remote-feishu/internal/adapter/claude"
	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/eventcontract"
)

func TestClaudeBackgroundStopReleasesSurfaceForNextMessage(t *testing.T) {
	svc, surface := claudeGoalTestSetup(t)
	tr := claude.NewTranslator("inst-1")
	observe := func(frame string) []eventcontract.Event {
		t.Helper()
		result, err := tr.ObserveServer([]byte(frame))
		if err != nil {
			t.Fatal(err)
		}
		var events []eventcontract.Event
		for _, event := range result.Events {
			events = append(events, svc.ApplyAgentEvent("inst-1", event)...)
		}
		return events
	}
	text := func(id, prompt string) []eventcontract.Event {
		return svc.ApplySurfaceAction(control.Action{Kind: control.ActionTextMessage,
			SurfaceSessionID: surface.SurfaceSessionID, ChatID: surface.ChatID,
			ActorUserID: surface.ActorUserID, MessageID: id, Text: prompt})
	}
	observe(`{"type":"system","subtype":"init","session_id":"thread-1","permissionMode":"default"}`)
	first := findPromptSendCommand(text("first", "Wait for tomorrow"))
	if first == nil {
		t.Fatal("first prompt did not dispatch")
	}
	if _, err := tr.TranslateCommand(*first); err != nil {
		t.Fatal(err)
	}
	observe(`{"type":"assistant","message":{"id":"tool","content":[{"type":"tool_use","id":"tool-bg","name":"Bash","input":{"run_in_background":true,"command":"sleep 300"}}]}}`)
	observe(`{"type":"system","subtype":"task_started","session_id":"thread-1","task_id":"task-bg","run_id":"run-bg","tool_use_id":"tool-bg","is_backgrounded":true}`)
	observe(`{"type":"result","subtype":"success","session_id":"thread-1","result":"Waiting"}`)
	stop := findAgentCommand(svc.ApplySurfaceAction(control.Action{Kind: control.ActionStop,
		SurfaceSessionID: surface.SurfaceSessionID, ChatID: surface.ChatID, ActorUserID: surface.ActorUserID}), agentproto.CommandTurnInterrupt)
	if stop == nil {
		t.Fatal("Stop did not target active background turn")
	}
	frames, err := tr.TranslateCommand(*stop)
	if err != nil || len(frames) != 2 {
		t.Fatalf("stop frames=%d err=%v", len(frames), err)
	}
	if findPromptSendCommand(text("next", "How is it going?")) != nil {
		t.Fatal("next prompt escaped cancellation barrier")
	}
	observe(`{"type":"system","subtype":"task_notification","session_id":"thread-1","task_id":"task-bg","run_id":"run-bg","tool_use_id":"tool-bg","status":"stopped"}`)
	for index, frame := range frames {
		var request map[string]any
		if err := json.Unmarshal(frame, &request); err != nil {
			t.Fatal(err)
		}
		ack, _ := json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "success", "request_id": request["request_id"], "response": map[string]any{"still_queued": []any{}},
		}})
		next := findPromptSendCommand(observe(string(ack)))
		if index == 0 && next != nil {
			t.Fatal("task stop ACK released queue before interrupt ACK")
		}
		if index == 1 && (next == nil || next.Origin.MessageID != "next") {
			t.Fatal("confirmed idle cancellation did not dispatch next user message")
		}
	}
}
