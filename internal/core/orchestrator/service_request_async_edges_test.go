package orchestrator

import (
	"encoding/json"
	"errors"
	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/frontstagecontract"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
	"testing"
	"time"
)

func TestAsyncQuestionActiveTurnSteerAndChangedTurnRetry(t *testing.T) {
	svc, surface, tr, question := setupAsyncQuestion(t)
	_, err := tr.ObserveServer([]byte(`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-1"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	command := submitAsyncAnswers(t, svc, question.RequestID)
	frames, err := tr.TranslateCommand(*command)
	if err != nil || len(frames) != 1 {
		t.Fatalf("frames=%q err=%v", frames, err)
	}
	var rpc struct {
		Method string `json:"method"`
		Params struct {
			ExpectedTurnID string `json:"expectedTurnId"`
		} `json:"params"`
	}
	if err := json.Unmarshal(frames[0], &rpc); err != nil {
		t.Fatal(err)
	}
	if rpc.Method != "turn/steer" || rpc.Params.ExpectedTurnID != "turn-1" {
		t.Fatalf("wrong route: %s", frames[0])
	}
	_, err = tr.ObserveServer([]byte(`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-new"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if frames, err = tr.TranslateCommand(*command); err == nil || len(frames) != 0 {
		t.Fatalf("changed turn accepted: %q %v", frames, err)
	}
	svc.HandleCommandDispatchFailure(surface.SurfaceSessionID, command.CommandID, err)
	request := activePendingRequest(surface)
	if request == nil || request.Phase != frontstagecontract.PhaseEditing || request.DraftAnswers["question-1"] != "Coffee" {
		t.Fatalf("not retryable: %+v", request)
	}
}

func TestAsyncQuestionIdleQueueFailureRestorationEdges(t *testing.T) {
	for _, kind := range []string{"transport rejected", "dispatch failure"} {
		t.Run(kind, func(t *testing.T) {
			svc, surface, _, question := setupAsyncQuestion(t)
			svc.ApplyAgentEvent("inst-1", agentproto.Event{Kind: agentproto.EventTurnCompleted, ThreadID: "thread-1", TurnID: "turn-1", Status: "completed"})
			command := submitAsyncAnswers(t, svc, question.RequestID)
			queueID := surface.ActiveQueueItemID
			if item := surface.QueueItems[queueID]; item == nil || item.Status != state.QueueItemDispatching {
				t.Fatalf("missing queue ownership: %+v", item)
			}
			if kind == "transport rejected" {
				svc.HandleCommandRejected("inst-1", agentproto.CommandAck{CommandID: command.CommandID, Error: "unavailable"})
			} else {
				svc.HandleCommandDispatchFailure(surface.SurfaceSessionID, command.CommandID, errors.New("disconnected"))
			}
			request := activePendingRequest(surface)
			if request == nil || request.PendingDispatchCommandID != "" || request.Phase != frontstagecontract.PhaseEditing || request.DraftAnswers["question-2"] != "15 minutes" {
				t.Fatalf("not restored: %+v", request)
			}
			if surface.ActiveQueueItemID != "" || svc.hasPendingRemoteTurn("inst-1") {
				t.Fatal("failure leaked ownership")
			}
			if surface.QueueItems[queueID].Status != state.QueueItemFailed {
				t.Fatal("failed answer queue not marked failed")
			}
		})
	}
}

func TestAsyncQuestionOriginCompletionPreservesOnlyAsync(t *testing.T) {
	svc, surface, _, question := setupAsyncQuestion(t)
	native := *activePendingRequest(surface)
	native.RequestID = "native-extra"
	native.Prompt = &agentproto.RequestPrompt{Type: agentproto.RequestTypeRequestUserInput}
	surface.PendingRequests[native.RequestID] = &native
	svc.ApplyAgentEvent("inst-1", agentproto.Event{Kind: agentproto.EventTurnCompleted, ThreadID: "thread-1", TurnID: "turn-1", Status: "completed"})
	if surface.PendingRequests["native-extra"] != nil || surface.PendingRequests[question.RequestID] == nil {
		t.Fatal("incorrect turn completion cleanup")
	}
	command := submitAsyncAnswers(t, svc, question.RequestID)
	if command == nil {
		t.Fatal("missing queued answer")
	}
	// Already dispatched RPC retains ownership until its real turn arrives.
	svc.stopSurface(surface)
	if activePendingRequest(surface) != nil {
		t.Fatal("stop retained question gate")
	}
}

func TestAsyncQuestionNativeHeadCompletionPromotesAsync(t *testing.T) {
	svc, surface, _, question := setupAsyncQuestion(t)
	async := activePendingRequest(surface)
	native := *async
	native.RequestID = "native-head"
	native.Prompt = &agentproto.RequestPrompt{Type: agentproto.RequestTypeRequestUserInput}
	surface.PendingRequests[native.RequestID] = &native
	surface.PendingRequestOrder = []string{native.RequestID, async.RequestID}
	async.LifecycleState = requestLifecycleQueuedInactive
	async.VisibilityState = requestVisibilityPendingVisibility
	async.DeliveryAttemptCount = 0
	async.LastDeliveryAttemptAt = time.Time{}
	if len(surface.PendingRequestOrder) != 2 || surface.PendingRequestOrder[0] != "native-head" || surface.PendingRequestOrder[1] != question.RequestID {
		t.Fatalf("wrong order: %v", surface.PendingRequestOrder)
	}
	if request := surface.PendingRequests[question.RequestID]; request == nil || request.LifecycleState != requestLifecycleQueuedInactive {
		t.Fatalf("async not queued: %+v", request)
	}
	events := svc.ApplyAgentEvent("inst-1", agentproto.Event{Kind: agentproto.EventTurnCompleted, ThreadID: "thread-1", TurnID: "turn-1", Status: "completed"})
	if head := activePendingRequest(surface); head == nil || head.RequestID != question.RequestID || head.LifecycleState == requestLifecycleQueuedInactive {
		t.Fatalf("async not activated: %+v", head)
	}
	if surface.PendingRequests["native-head"] != nil {
		t.Fatal("native head did not expire")
	}
	rendered := false
	for _, event := range events {
		if event.RequestView != nil && event.RequestView.RequestID == question.RequestID {
			rendered = true
		}
	}
	if !rendered {
		t.Fatalf("surviving async request not rendered: %+v", events)
	}
}
