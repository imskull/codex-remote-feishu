package claude

import (
	"testing"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
)

func backgroundStopAck(t *testing.T, tr *Translator, frame []byte, rejected bool) Result {
	t.Helper()
	response := map[string]any{"request_id": decodeFrame(t, frame)["request_id"], "subtype": "success", "response": map[string]any{"still_queued": []any{}}}
	if rejected {
		response["subtype"] = "error"
		response["error"] = "Stop rejected"
	}
	return observeClaude(t, tr, map[string]any{"type": "control_response", "response": response})
}

func assertBackgroundStopped(t *testing.T, result Result, turnID string) {
	t.Helper()
	count := 0
	for _, event := range result.Events {
		if event.Kind == agentproto.EventTurnCompleted {
			count++
			if event.Status != "interrupted" || event.TurnID != turnID {
				t.Fatalf("wrong cancellation: %#v", event)
			}
		}
	}
	if count != 1 {
		t.Fatalf("want one interrupted completion, got %#v", result.Events)
	}
}

func TestClaudeBackgroundStopCancelsTasksAndCompletesIdleTurn(t *testing.T) {
	for _, notificationsFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "native_order", false: "acks_first"}[notificationsFirst], func(t *testing.T) {
			tr := NewTranslator("inst-1")
			threadID, turnID := startClaudeTurn(t, tr, "default")
			observeClaude(t, tr, claudeBackgroundTool(t, tr, "Bash", "tool-bg", "task-bg", "run-bg"))
			observeClaude(t, tr, claudeBackgroundResult("Waiting for tomorrow"))
			frames, err := tr.TranslateCommand(agentproto.Command{CommandID: "stop", Kind: agentproto.CommandTurnInterrupt, Target: agentproto.Target{ThreadID: threadID, TurnID: turnID}})
			if err != nil || len(frames) != 2 {
				t.Fatalf("want task stop then interrupt, frames=%d err=%v", len(frames), err)
			}
			first := decodeFrame(t, frames[0])["request"].(map[string]any)
			if first["subtype"] != "stop_task" || first["task_id"] != "task-bg" {
				t.Fatalf("wrong task stop: %#v", first)
			}
			notification := claudeBackgroundNotification("task-bg", "run-bg", "tool-bg")
			notification["status"] = "stopped"
			if notificationsFirst {
				assertClaudeBackgroundYield(t, tr, turnID, observeClaude(t, tr, notification))
			}
			assertClaudeBackgroundYield(t, tr, turnID, backgroundStopAck(t, tr, frames[0], false))
			last := backgroundStopAck(t, tr, frames[1], false)
			if !notificationsFirst {
				assertClaudeBackgroundYield(t, tr, turnID, last)
				last = observeClaude(t, tr, notification)
			}
			assertBackgroundStopped(t, last, turnID)
			if tr.activeTurn != nil {
				t.Fatal("idle turn still owns the queue")
			}
			// Repeated acknowledgements cannot finish a later request.
			if result := backgroundStopAck(t, tr, frames[1], false); len(result.Events) != 0 {
				t.Fatalf("duplicate ack emitted events: %#v", result.Events)
			}
		})
	}
}

func TestClaudeBackgroundStopWaitsForInflightRootResult(t *testing.T) {
	tr := NewTranslator("inst-1")
	threadID, turnID := startClaudeTurn(t, tr, "default")
	observeClaude(t, tr, claudeBackgroundTool(t, tr, "Bash", "tool-bg", "task-bg", "run-bg"))
	observeClaude(t, tr, claudeBackgroundResult("Waiting"))
	frames, err := tr.TranslateCommand(agentproto.Command{CommandID: "stop", Kind: agentproto.CommandTurnInterrupt, Target: agentproto.Target{ThreadID: threadID, TurnID: turnID}})
	if err != nil || len(frames) != 2 {
		t.Fatalf("frames=%d err=%v", len(frames), err)
	}
	observeClaude(t, tr, map[string]any{"type": "system", "subtype": "status", "status": "requesting", "session_id": threadID})
	observeClaude(t, tr, claudeBackgroundNotification("task-bg", "run-bg", "tool-bg"))
	for _, frame := range frames {
		assertClaudeBackgroundYield(t, tr, turnID, backgroundStopAck(t, tr, frame, false))
	}
	assertBackgroundStopped(t, observeClaude(t, tr, claudeBackgroundResult("Cancelled")), turnID)
}

func TestClaudeBackgroundStopRejectionDoesNotReleaseTurn(t *testing.T) {
	tr := NewTranslator("inst-1")
	threadID, turnID := startClaudeTurn(t, tr, "default")
	observeClaude(t, tr, claudeBackgroundTool(t, tr, "Bash", "tool-bg", "task-bg", "run-bg"))
	observeClaude(t, tr, claudeBackgroundResult("Waiting"))
	frames, err := tr.TranslateCommand(agentproto.Command{CommandID: "stop", Kind: agentproto.CommandTurnInterrupt, Target: agentproto.Target{ThreadID: threadID, TurnID: turnID}})
	if err != nil || len(frames) != 2 {
		t.Fatalf("frames=%d err=%v", len(frames), err)
	}
	assertClaudeBackgroundYield(t, tr, turnID, backgroundStopAck(t, tr, frames[0], true))
	assertClaudeBackgroundYield(t, tr, turnID, backgroundStopAck(t, tr, frames[1], false))
	terminal := claudeBackgroundResult("Foreground stopped; background cancellation failed")
	terminal["subtype"] = "error_during_execution"
	assertClaudeBackgroundYield(t, tr, turnID, observeClaude(t, tr, terminal))
}

func TestClaudeBackgroundStopRejectsWrongTurn(t *testing.T) {
	tr := NewTranslator("inst-1")
	threadID, _ := startClaudeTurn(t, tr, "default")
	observeClaude(t, tr, claudeBackgroundTool(t, tr, "Bash", "tool-bg", "task-bg", "run-bg"))
	frames, err := tr.TranslateCommand(agentproto.Command{CommandID: "stale-stop", Kind: agentproto.CommandTurnInterrupt, Target: agentproto.Target{ThreadID: threadID, TurnID: "old-turn"}})
	if err == nil || len(frames) != 0 || tr.activeTurn.InterruptRequested {
		t.Fatalf("stale stop affected current work: frames=%d err=%v", len(frames), err)
	}
}

func TestClaudeBackgroundStopIncludesTaskRegisteredAfterInterrupt(t *testing.T) {
	tr := NewTranslator("inst-1")
	threadID, turnID := startClaudeTurn(t, tr, "default")
	observeClaude(t, tr, claudeBackgroundTool(t, tr, "Bash", "tool-1", "task-1", "run-1"))
	frames, err := tr.TranslateCommand(agentproto.Command{CommandID: "stop", Kind: agentproto.CommandTurnInterrupt, Target: agentproto.Target{ThreadID: threadID, TurnID: turnID}})
	if err != nil {
		t.Fatal(err)
	}
	late := observeClaude(t, tr, claudeBackgroundTool(t, tr, "Bash", "tool-2", "task-2", "run-2"))
	if len(late.OutboundToClaude) != 2 {
		t.Fatalf("late task was not cancelled: %d frames", len(late.OutboundToClaude))
	}
	observeClaude(t, tr, claudeBackgroundNotification("task-1", "run-1", "tool-1"))
	observeClaude(t, tr, claudeBackgroundNotification("task-2", "run-2", "tool-2"))
	for _, frame := range append(frames, late.OutboundToClaude...) {
		assertClaudeBackgroundYield(t, tr, turnID, backgroundStopAck(t, tr, frame, false))
	}
	assertBackgroundStopped(t, observeClaude(t, tr, claudeBackgroundResult("Stopped")), turnID)
}

func TestClaudeBackgroundStopRetryIgnoresOldAcks(t *testing.T) {
	tr := NewTranslator("inst-1")
	threadID, turnID := startClaudeTurn(t, tr, "default")
	observeClaude(t, tr, claudeBackgroundTool(t, tr, "Bash", "tool-bg", "task-bg", "run-bg"))
	observeClaude(t, tr, claudeBackgroundResult("Waiting"))
	command := agentproto.Command{CommandID: "stop-1", Kind: agentproto.CommandTurnInterrupt, Target: agentproto.Target{ThreadID: threadID, TurnID: turnID}}
	old, _ := tr.TranslateCommand(command)
	command.CommandID = "stop-2"
	current, _ := tr.TranslateCommand(command)
	observeClaude(t, tr, claudeBackgroundNotification("task-bg", "run-bg", "tool-bg"))
	for _, frame := range old {
		assertClaudeBackgroundYield(t, tr, turnID, backgroundStopAck(t, tr, frame, false))
	}
	assertClaudeBackgroundYield(t, tr, turnID, backgroundStopAck(t, tr, current[0], false))
	assertBackgroundStopped(t, backgroundStopAck(t, tr, current[1], false), turnID)
}
