package orchestrator

import (
	"strings"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/eventcontract"
	"github.com/kxn/codex-remote-feishu/internal/core/frontstagecontract"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
)

func isConversationInputRequest(request *state.RequestPromptRecord) bool {
	return request != nil && request.Prompt != nil && request.Prompt.ResponseMode == agentproto.RequestResponseModeConversationInput
}

// Async questions invite ordinary conversation input. They outlive the turn
// that asked them, but route changes and explicit cleanup still invalidate them.
func (s *Service) clearCompletedTurnRequests(instanceID, threadID, turnID string) []eventcontract.Event {
	var events []eventcontract.Event
	for _, surface := range s.findAttachedSurfaces(instanceID) {
		previousActive := activePendingRequestID(surface)
		for requestID, request := range surface.PendingRequests {
			if !requestMatchesTurn(request, threadID, turnID) || isConversationInputRequest(request) {
				continue
			}
			markRequestAborted(request, frontstagecontract.PhaseExpired)
			removePendingRequest(surface, requestID)
			clearSurfaceRequestCaptureByRequestID(surface, requestID)
		}
		if previousActive != activePendingRequestID(surface) {
			events = append(events, s.activatePendingRequest(surface, activePendingRequest(surface), "")...)
		}
	}
	return events
}

func conversationInputAnswerText(request *state.RequestPromptRecord) string {
	lines := []string{"Answers to your questions:"}
	for _, question := range request.Questions {
		answer := strings.TrimSpace(request.DraftAnswers[question.ID])
		if answer == "" {
			continue
		}
		lines = append(lines, question.Question+"\n"+answer)
	}
	return strings.Join(lines, "\n\n")
}

func (s *Service) prepareConversationInputResponse(request *state.RequestPromptRecord, command *agentproto.Command) {
	command.Request.ResponseMode = agentproto.RequestResponseModeConversationInput
	command.Prompt.Inputs = []agentproto.Input{{Type: agentproto.InputText, Text: conversationInputAnswerText(request)}}
	// The originating turn is provenance. Steer only the current exact turn;
	// the adapter rejects a race rather than starting an unowned replacement.
	if inst := s.root.Instances[request.InstanceID]; inst != nil && inst.ActiveThreadID == request.ThreadID {
		command.Target.TurnID = inst.ActiveTurnID
	}
	command.Target.UseActiveTurnIfOmitted = false
	if inst := s.root.Instances[request.InstanceID]; inst != nil {
		command.Target.CWD = inst.WorkspaceRoot
		if thread := inst.Threads[request.ThreadID]; thread != nil {
			command.Target.CWD = thread.CWD
		}
	}
}

func (s *Service) cancelConversationInputRequest(surface *state.SurfaceConsoleRecord, request *state.RequestPromptRecord) []eventcontract.Event {
	markRequestAborted(request, frontstagecontract.PhaseCancelled)
	events := []eventcontract.Event{s.requestPromptInlinePhaseEvent(surface, request, "", frontstagecontract.PhaseCancelled, "已放弃答题。")}
	removePendingRequest(surface, request.RequestID)
	clearSurfaceRequestCaptureByRequestID(surface, request.RequestID)
	return append(events, s.activatePendingRequest(surface, activePendingRequestInLane(surface, request.SideSessionID), "")...)
}

func (s *Service) restoreConversationInputProblem(instanceID string, problem agentproto.ErrorInfo) []eventcontract.Event {
	surface, request := s.findPendingRequestByCommandID(problem.CommandID)
	if !isConversationInputRequest(request) || request.InstanceID != instanceID {
		return nil
	}
	return s.restoreConversationInputDispatch(surface, request, "dispatch_failed")
}

func (s *Service) restoreConversationInputDispatch(surface *state.SurfaceConsoleRecord, request *state.RequestPromptRecord, code string) []eventcontract.Event {
	var events []eventcontract.Event
	if item := surface.QueueItems[request.LocalMeta["conversationQueueID"]]; item != nil && item.ID == surface.ActiveQueueItemID && item.Status == state.QueueItemDispatching {
		item.Status = state.QueueItemFailed
		s.clearSurfaceActiveQueueItem(surface, item.ID)
		s.clearRemoteOwnership(surface)
		events = append(events, s.pendingInputEvents(surface, control.PendingInputState{QueueItemID: item.ID, Status: string(item.Status), QueueOff: true}, queueItemSourceMessageIDs(item))...)
	}
	return append(events, s.restorePendingRequestDispatch(surface, request.PendingDispatchCommandID, code)...)
}

func (s *Service) enqueueConversationInputResponse(surface *state.SurfaceConsoleRecord, request *state.RequestPromptRecord, action control.Action) []eventcontract.Event {
	if blocked := s.blockFeishuRoomActiveDispatch(surface); blocked != nil {
		return blocked
	}
	inst := s.root.Instances[request.InstanceID]
	cwd := inst.WorkspaceRoot
	if thread := inst.Threads[request.ThreadID]; thread != nil && thread.CWD != "" {
		cwd = thread.CWD
	}
	text := conversationInputAnswerText(request)
	plan := agentproto.DefaultPromptDispatchPlanForExecutionThread(request.ThreadID)
	plan.CWD = cwd
	item := &state.QueueItemRecord{
		SurfaceSessionID:        surface.SurfaceSessionID,
		ActorUserID:             surface.ActorUserID,
		SourceKind:              state.QueueItemSourceUser,
		SourceMessageID:         action.MessageID,
		SourceMessagePreview:    normalizeSourceMessagePreview(text),
		SourceMessageIDs:        []string{action.MessageID},
		Inputs:                  []agentproto.Input{{Type: agentproto.InputText, Text: text}},
		FrozenDispatchPlan:      plan,
		FrozenOverride:          s.resolveFrozenPromptOverride(inst, surface, request.ThreadID, cwd, surface.PromptOverride),
		FrozenPlanMode:          s.freezePlanModeForPrompt(surface),
		CodexAdmissionRef:       s.freezeCodexAdmissionRefForPrompt(surface),
		CodexConnectionContract: s.freezeCodexConnectionContractForPrompt(surface),
		CodexThreadPolicy:       s.freezeCodexThreadPolicyForPrompt(surface),
		RouteModeAtEnqueue:      state.RouteModePinned,
		Status:                  state.QueueItemQueued,
	}
	// Associate before enqueue can synchronously create the dispatch command.
	if request.LocalMeta == nil {
		request.LocalMeta = map[string]string{}
	}
	markRequestSubmitting(request, "")
	bumpRequestCardRevision(request)
	events := []eventcontract.Event{s.requestPromptInlinePhaseEvent(surface, request, "", frontstagecontract.PhaseWaitingDispatch, "答案已进入会话队列，等待本地后端接收。")}
	events = append(events, s.enqueuePreparedQueueItemForRequest(surface, item, true, request)...)
	return events
}

func (s *Service) bindConversationInputQueueCommand(surface *state.SurfaceConsoleRecord, item *state.QueueItemRecord, command *agentproto.Command) {
	for _, request := range surface.PendingRequests {
		if !isConversationInputRequest(request) || request.LocalMeta["conversationQueueID"] != item.ID {
			continue
		}
		command.CommandID = s.nextRequestDispatchCommandID()
		command.Request = agentproto.Request{RequestID: request.RequestID, ResponseMode: agentproto.RequestResponseModeConversationInput}
		markRequestSubmitting(request, command.CommandID)
		return
	}
}

func conversationInputRequestHint() string {
	return "回答会发送到提问的会话；Agent 可以在等待回答时继续工作。可点选答案或输入其他回答；使用 /stop 可放弃当前请求。"
}
