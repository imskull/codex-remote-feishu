package codex

import (
	"encoding/json"
	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"testing"
)

func TestConversationResponseTransport(t *testing.T) {
	for _, active := range []bool{false, true} {
		for _, rejected := range []bool{false, true} {
			tr := NewTranslator("test")
			tr.currentThreadID = "thread"
			if active {
				tr.activeTurnByThread["thread"] = "current"
			}
			command := agentproto.Command{CommandID: "command", Kind: agentproto.CommandRequestRespond, Target: agentproto.Target{ThreadID: "thread"}, Request: agentproto.Request{RequestID: "question", ResponseMode: agentproto.RequestResponseModeConversationInput}, Prompt: agentproto.Prompt{Inputs: []agentproto.Input{{Type: agentproto.InputText, Text: "answer"}}}}
			if active {
				command.Target.TurnID = "current"
			} else {
				command.Kind = agentproto.CommandPromptSend
			}
			frames, err := tr.TranslateCommand(command)
			if err != nil || len(frames) != 1 {
				t.Fatalf("translate: %v %q", err, frames)
			}
			var request map[string]any
			if err := json.Unmarshal(frames[0], &request); err != nil {
				t.Fatal(err)
			}
			expected := "turn/start"
			if active {
				expected = "turn/steer"
			}
			if request["method"] != expected || request["result"] != nil {
				t.Fatalf("wrong transport: %v", request)
			}
			params := request["params"].(map[string]any)
			if params["threadId"] != "thread" || (active && params["expectedTurnId"] != "current") {
				t.Fatal(params)
			}
			response := map[string]any{"id": request["id"], "result": map[string]any{}}
			if rejected {
				response["error"] = map[string]any{"code": -1, "message": "turn changed"}
				delete(response, "result")
			}
			raw, _ := json.Marshal(response)
			result, err := tr.observeServer(raw)
			if err != nil || len(result.Events) != 1 {
				t.Fatalf("response: %v %+v", err, result)
			}
			if rejected {
				if result.Events[0].Kind == agentproto.EventRequestResolved {
					t.Fatal("rejection resolved request")
				}
			} else if result.Events[0].Kind != agentproto.EventRequestResolved || result.Events[0].RequestID != "question" {
				t.Fatal(result.Events)
			}
		}
	}
}

func TestConversationResponseRequiresThreadAndText(t *testing.T) {
	tr := NewTranslator("test")
	command := agentproto.Command{Request: agentproto.Request{RequestID: "q", ResponseMode: agentproto.RequestResponseModeConversationInput}}
	if _, err := tr.translateConversationResponse(command); err == nil {
		t.Fatal("missing thread accepted")
	}
	command.Target.ThreadID = "thread"
	if _, err := tr.translateConversationResponse(command); err == nil {
		t.Fatal("missing input accepted")
	}
}

func conversationCommand() agentproto.Command {
	return agentproto.Command{CommandID: "command", Kind: agentproto.CommandPromptSend, Target: agentproto.Target{ThreadID: "thread"}, Origin: agentproto.Origin{Surface: "surface"}, Request: agentproto.Request{RequestID: "question", ResponseMode: agentproto.RequestResponseModeConversationInput}, Prompt: agentproto.Prompt{Inputs: []agentproto.Input{{Type: agentproto.InputText, Text: "answer"}}}}
}

func TestConversationResponseResumeWaitsForTurnRPC(t *testing.T) {
	for _, rejected := range []bool{false, true} {
		tr := NewTranslator("test")
		frames, err := tr.TranslateCommand(conversationCommand())
		if err != nil || len(frames) != 1 {
			t.Fatalf("translate: %v %q", err, frames)
		}
		var resume map[string]any
		if err := json.Unmarshal(frames[0], &resume); err != nil {
			t.Fatal(err)
		}
		if resume["method"] != "thread/resume" {
			t.Fatal(resume)
		}
		response := map[string]any{"id": resume["id"], "result": map[string]any{"thread": map[string]any{"id": "thread"}}}
		if rejected {
			delete(response, "result")
			response["error"] = map[string]any{"code": -1, "message": "resume rejected"}
		}
		raw, _ := json.Marshal(response)
		result, err := tr.observeServer(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range result.Events {
			if event.Kind == agentproto.EventRequestResolved {
				t.Fatal("resume prematurely resolved question")
			}
		}
		if rejected {
			if len(result.Events) != 1 || result.Events[0].Problem == nil || result.Events[0].Problem.CommandID != "command" || result.Events[0].Problem.SurfaceSessionID != "surface" {
				t.Fatalf("uncorrelated error: %+v", result)
			}
			if len(result.OutboundToCodex) != 0 {
				t.Fatal("rejected resume started turn")
			}
			continue
		}
		if len(result.OutboundToCodex) != 1 {
			t.Fatalf("missing turn start: %+v", result)
		}
		var start map[string]any
		if err := json.Unmarshal(result.OutboundToCodex[0], &start); err != nil {
			t.Fatal(err)
		}
		if start["method"] != "turn/start" {
			t.Fatal(start)
		}
		raw, _ = json.Marshal(map[string]any{"id": start["id"], "result": map[string]any{}})
		result, err = tr.observeServer(raw)
		if err != nil || len(result.Events) != 1 || result.Events[0].Kind != agentproto.EventRequestResolved || result.Events[0].RequestID != "question" {
			t.Fatalf("turn response: %v %+v", err, result)
		}
	}
}

func TestConversationResponseRejectsTurnRace(t *testing.T) {
	for _, kind := range []agentproto.CommandKind{agentproto.CommandRequestRespond, agentproto.CommandPromptSend} {
		tr := NewTranslator("test")
		tr.currentThreadID = "thread"
		tr.activeTurnByThread["thread"] = "replacement"
		command := conversationCommand()
		command.Kind = kind
		command.Target.TurnID = "stale"
		if frames, err := tr.TranslateCommand(command); err == nil || len(frames) != 0 {
			t.Fatalf("stale turn dispatched: %v %q", err, frames)
		}
		if len(tr.pendingConversationResponses) != 0 {
			t.Fatal("rejected command tracked RPC")
		}
	}
	tr := NewTranslator("test")
	command := conversationCommand()
	command.Kind = agentproto.CommandRequestRespond
	command.Target.TurnID = "completed"
	if frames, err := tr.TranslateCommand(command); err == nil || len(frames) != 0 {
		t.Fatalf("completed turn dispatched: %v %q", err, frames)
	}
}
