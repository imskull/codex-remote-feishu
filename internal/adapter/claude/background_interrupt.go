package claude

import (
	"sort"
	"strings"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/xutil"
)

// Native interrupt only aborts foreground work. A yielded Bash task needs
// stop_task, and an idle root emits no further result after interruption.
type backgroundInterrupt struct {
	CommandID          string
	Pending            map[string]bool
	Stopping           map[string]bool
	Failed             bool
	IdleAck            bool
	TerminalResultSeen bool
	LatestInterruptID  string
}

func (t *Translator) stopNewBackgroundTasks() [][]byte {
	turn := t.activeTurn
	if turn == nil || !turn.InterruptRequested {
		return nil
	}
	if turn.BackgroundInterrupt == nil {
		turn.BackgroundInterrupt = &backgroundInterrupt{CommandID: turn.InterruptCommandID, Pending: map[string]bool{}, Stopping: map[string]bool{}}
	}
	cancel := turn.BackgroundInterrupt
	var runIDs []string
	for runID := range turn.BackgroundTasks {
		if !cancel.Stopping[runID] {
			runIDs = append(runIDs, runID)
		}
	}
	sort.Strings(runIDs)
	var frames [][]byte
	for _, runID := range runIDs {
		cancel.Stopping[runID] = true
		frames = append(frames, t.backgroundControlFrame("stop_task", map[string]any{"task_id": turn.BackgroundTasks[runID].TaskID}))
	}
	if len(frames) != 0 {
		// Also fence callbacks queued by these stops; newly registered tasks
		// during cancellation receive their own stop and another interrupt.
		frames = append(frames, t.backgroundInterruptFrame())
	}
	return frames
}

func (t *Translator) backgroundInterruptFrame() []byte {
	t.activeTurn.BackgroundInterrupt.IdleAck = false
	return t.backgroundControlFrame("interrupt", nil)
}

func (t *Translator) backgroundControlFrame(kind string, request map[string]any) []byte {
	if request == nil {
		request = map[string]any{}
	}
	request["subtype"] = kind
	requestID := t.nextNativeID(kind)
	cancel := t.activeTurn.BackgroundInterrupt
	cancel.Pending[requestID] = true
	if kind == "interrupt" {
		cancel.LatestInterruptID = requestID
	}
	t.pendingControlReplies[requestID] = pendingControlReply{CommandID: cancel.CommandID, Kind: kind, TurnID: t.activeTurn.TurnID}
	// The payload contains only strings, so JSON marshaling cannot fail.
	frame, _ := marshalNDJSON(map[string]any{"type": "control_request", "request_id": requestID, "request": request})
	return frame
}

func (t *Translator) observeBackgroundStopResponse(pending pendingControlReply, requestID string, response map[string]any) bool {
	turn := t.activeTurn
	if turn == nil || pending.TurnID != turn.TurnID || turn.BackgroundInterrupt == nil {
		return false
	}
	cancel := turn.BackgroundInterrupt
	if !cancel.Pending[requestID] {
		return false
	}
	delete(cancel.Pending, requestID)
	if xutil.LookupStringFromAny(response["subtype"]) != "success" {
		cancel.Failed = true
		return true
	}
	if pending.Kind == "interrupt" && requestID == cancel.LatestInterruptID {
		// Only the observed native empty queue acknowledgement is evidence of
		// idle cancellation. Older/unknown response shapes remain conservative.
		queued, ok := lookupMap(response, "response")["still_queued"].([]any)
		cancel.IdleAck = ok && len(queued) == 0
	}
	return true
}

func (t *Translator) observeRootActivity(message map[string]any) {
	turn := t.activeTurn
	if turn == nil || strings.TrimSpace(xutil.LookupStringFromAny(message["parent_tool_use_id"])) != "" {
		return
	}
	if sessionID := xutil.LookupStringFromAny(message["session_id"]); sessionID != "" && sessionID != turn.ThreadID {
		return
	}
	switch xutil.LookupStringFromAny(message["type"]) {
	case "assistant":
		turn.NativeResultPending = true
	case "stream_event":
		if xutil.LookupStringFromAny(lookupMap(message, "event")["type"]) == "message_start" {
			turn.NativeResultPending = true
		}
	case "system":
		if xutil.LookupStringFromAny(message["subtype"]) == "status" && xutil.LookupStringFromAny(message["status"]) == "requesting" {
			turn.NativeResultPending = true
		}
	}
}

func (t *Translator) finishBackgroundInterrupt() []agentproto.Event {
	turn := t.activeTurn
	if turn == nil || turn.BackgroundInterrupt == nil || turn.NativeResultPending || len(turn.BackgroundTasks) != 0 {
		return nil
	}
	cancel := turn.BackgroundInterrupt
	if cancel.Failed || (!cancel.IdleAck && !cancel.TerminalResultSeen) || len(cancel.Pending) != 0 {
		return nil
	}
	return t.completeActiveTurn("interrupted", "", nil)
}

func (t *Translator) backgroundStopFailureNotice(pending pendingControlReply, reason string) []agentproto.Event {
	if t.activeTurn == nil || pending.TurnID != t.activeTurn.TurnID {
		return nil
	}
	return []agentproto.Event{{
		Kind: agentproto.EventProtocolNotice, CommandID: pending.CommandID,
		ThreadID: t.activeTurn.ThreadID, TurnID: pending.TurnID,
		ProtocolNotice: &agentproto.ProtocolNotice{
			Method: pending.Kind, Kind: "claude_stop_rejected", Severity: "warning",
			ThreadID: t.activeTurn.ThreadID, TurnID: pending.TurnID,
			Summary: "Claude 拒绝停止后台任务；请重试停止或解除接管。", Details: reason,
		},
	}}
}
