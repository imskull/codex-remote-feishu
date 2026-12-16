package orchestrator

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kxn/codex-remote-feishu/internal/adapter/codex"
	"github.com/kxn/codex-remote-feishu/internal/adapter/feishu/projector"
	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/frontstagecontract"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
)

func setupAsyncQuestion(t *testing.T) (*Service, *state.SurfaceConsoleRecord, *codex.Translator, agentproto.Event) {
	t.Helper()
	now := time.Date(2026, 12, 16, 13, 53, 54, 0, time.UTC)
	svc := newServiceForTest(&now)
	surface := setupAutoWhipSurface(t, svc)
	surface.AutoWhip.Enabled = false
	startRemoteTurnForAutoWhipTest(t, svc, "message-1", "Ask questions", "turn-1")
	tr := codex.NewTranslator("inst-1")
	if _, err := tr.ObserveServer([]byte(`{"method":"thread/started","params":{"thread":{"id":"thread-1","cwd":"/data/dl/droid"}}}`)); err != nil {
		t.Fatal(err)
	}
	result, err := tr.ObserveServer([]byte(`{"method":"item/completed","params":{"threadId":"thread-1","turnId":"turn-1","item":{"type":"agentMessage","id":"call-question","text":"Which break? How long?","phase":"final_answer","delivery":"async","questions":[{"title":"Which break?","options":["Coffee","Walk"]},{"title":"How long?","options":["15 minutes","10 minutes"]}]}}}`))
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("translate questions: %+v, %v", result, err)
	}
	event := result.Events[0]
	events := svc.ApplyAgentEvent("inst-1", event)
	if len(events) == 0 || activePendingRequest(surface) == nil {
		t.Fatalf("question was not presented: %+v", events)
	}
	return svc, surface, tr, event
}

func submitAsyncAnswers(t *testing.T, svc *Service, requestID string) *agentproto.Command {
	t.Helper()
	events := svc.ApplySurfaceAction(control.Action{Kind: control.ActionRespondRequest, SurfaceSessionID: "surface-1", MessageID: "question-card", Request: testRequestAction(requestID, "request_user_input", "", map[string][]string{"question-1": {"Coffee"}, "question-2": {"15 minutes"}}, 0)})
	for _, event := range events {
		if event.Command != nil {
			return event.Command
		}
	}
	t.Fatalf("no response command: %+v", events)
	return nil
}

func TestAsyncQuestionCardRoundTripAfterTurnCompletes(t *testing.T) {
	svc, surface, tr, event := setupAsyncQuestion(t)
	request := activePendingRequest(surface)
	view := svc.requestPromptView(request, "")
	card, _ := json.Marshal(projector.RequestPromptElements(view, "current-daemon"))
	if !strings.Contains(string(card), `"Coffee"`) || !strings.Contains(string(card), `"button"`) || !strings.Contains(string(card), `current-daemon`) {
		t.Fatalf("selectable card missing: %s", card)
	}
	request.DraftAnswers = map[string]string{"question-1": "Coffee"}
	if duplicate := svc.ApplyAgentEvent("inst-1", event); len(duplicate) != 0 || request != activePendingRequest(surface) {
		t.Fatalf("duplicate reset request: %+v", duplicate)
	}
	svc.ApplyAgentEvent("inst-1", agentproto.Event{Kind: agentproto.EventTurnCompleted, ThreadID: "thread-1", TurnID: "turn-1", Status: "completed"})
	if activePendingRequest(surface) != request {
		t.Fatal("turn completion discarded unanswered async questions")
	}
	// Existing persisted prompt carries the explicit transport discriminator.
	raw, _ := json.Marshal(request)
	var restored state.RequestPromptRecord
	if err := json.Unmarshal(raw, &restored); err != nil || !isConversationInputRequest(&restored) {
		t.Fatalf("lost response mode: %v", err)
	}
	command := submitAsyncAnswers(t, svc, event.RequestID)
	if command.Request.ResponseMode != agentproto.RequestResponseModeConversationInput || command.Kind != agentproto.CommandPromptSend || command.Target.ThreadID != "thread-1" || command.Target.TurnID != "" || !strings.Contains(command.Prompt.Inputs[0].Text, "How long?\n15 minutes") {
		t.Fatalf("wrong conversational response: %+v", command)
	}
	svc.HandleCommandAccepted("inst-1", agentproto.CommandAck{CommandID: command.CommandID, Accepted: true})
	if request.PendingDispatchCommandID != command.CommandID {
		t.Fatal("transport ack prematurely resolved request")
	}
	frames, err := tr.TranslateCommand(*command)
	if err != nil || len(frames) != 1 {
		t.Fatalf("response translation: %v, %v", frames, err)
	}
	var rpc map[string]any
	json.Unmarshal(frames[0], &rpc)
	if rpc["method"] != "turn/start" || rpc["result"] != nil {
		t.Fatalf("async answer became native RPC result: %s", frames[0])
	}
	ack, _ := json.Marshal(map[string]any{"id": rpc["id"], "result": map[string]any{"turn": map[string]any{"id": "turn-2"}}})
	result, err := tr.ObserveServer(ack)
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("response acknowledgment: %+v %v", result, err)
	}
	for _, e := range result.Events {
		svc.ApplyAgentEvent("inst-1", e)
	}
	if activePendingRequest(surface) != nil {
		t.Fatal("consumed async answer left question gate active")
	}
	svc.ApplyAgentEvent("inst-1", agentproto.Event{Kind: agentproto.EventTurnStarted, ThreadID: "thread-1", TurnID: "turn-2", Initiator: agentproto.Initiator{Kind: agentproto.InitiatorRemoteSurface, SurfaceSessionID: "surface-1"}})
	if item := surface.QueueItems[surface.ActiveQueueItemID]; item == nil || item.Status != state.QueueItemRunning {
		t.Fatalf("answer turn lost queue ownership: %+v", item)
	}
	stale := svc.ApplySurfaceAction(control.Action{Kind: control.ActionRespondRequest, SurfaceSessionID: "surface-1", Request: testRequestAction(event.RequestID, "request_user_input", "", nil, 0)})
	if len(stale) == 0 || stale[0].Notice == nil || stale[0].Notice.Code != "request_expired" {
		t.Fatalf("stale question accepted: %+v", stale)
	}
}

func TestAsyncQuestionRejectedResponseRestoresAnswers(t *testing.T) {
	svc, surface, tr, event := setupAsyncQuestion(t)
	svc.ApplyAgentEvent("inst-1", agentproto.Event{Kind: agentproto.EventTurnCompleted, ThreadID: "thread-1", TurnID: "turn-1", Status: "completed"})
	command := submitAsyncAnswers(t, svc, event.RequestID)
	svc.HandleCommandAccepted("inst-1", agentproto.CommandAck{CommandID: command.CommandID, Accepted: true})
	frames, err := tr.TranslateCommand(*command)
	if err != nil {
		t.Fatal(err)
	}
	var rpc map[string]any
	json.Unmarshal(frames[0], &rpc)
	failure, _ := json.Marshal(map[string]any{"id": rpc["id"], "error": map[string]any{"code": -1, "message": "turn changed"}})
	result, err := tr.ObserveServer(failure)
	if err != nil || len(result.Events) != 1 {
		t.Fatalf("rejection: %+v %v", result, err)
	}
	events := svc.ApplyAgentEvent("inst-1", result.Events[0])
	request := activePendingRequest(surface)
	if request == nil || request.PendingDispatchCommandID != "" || request.Phase != frontstagecontract.PhaseEditing || request.DraftAnswers["question-2"] != "15 minutes" || len(events) == 0 {
		t.Fatalf("response not retryable: %+v %+v", request, events)
	}
	if surface.ActiveQueueItemID != "" || svc.hasPendingRemoteTurn("inst-1") {
		t.Fatal("rejected answer retained queue ownership")
	}
}

func TestAsyncQuestionCancelDoesNotInterruptNewTurn(t *testing.T) {
	svc, surface, _, event := setupAsyncQuestion(t)
	events := svc.ApplySurfaceAction(control.Action{Kind: control.ActionControlRequest, SurfaceSessionID: "surface-1", RequestControl: &control.ActionRequestControl{RequestID: event.RequestID, RequestType: "request_user_input", Control: frontstagecontract.RequestControlCancelTurn}})
	for _, e := range events {
		if e.Command != nil {
			t.Fatalf("cancel interrupted a turn: %+v", e.Command)
		}
	}
	if activePendingRequest(surface) != nil {
		t.Fatal("cancel left question active")
	}
}

func TestAsyncQuestionStopAndRouteCleanupExpireCards(t *testing.T) {
	for _, cleanup := range []string{"stop", "route"} {
		t.Run(cleanup, func(t *testing.T) {
			svc, surface, _, event := setupAsyncQuestion(t)
			if cleanup == "stop" {
				_ = submitAsyncAnswers(t, svc, event.RequestID)
				svc.stopSurface(surface)
			} else {
				clearSurfaceRequestsForTurn(surface, "thread-1", "")
			}
			if activePendingRequest(surface) != nil {
				t.Fatal("cleanup retained async request")
			}
		})
	}
}
