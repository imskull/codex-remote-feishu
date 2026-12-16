package codex

import (
	"testing"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
)

func TestAsyncQuestionsCompleted(t *testing.T) {
	for _, tc := range []struct {
		name, item string
		want       bool
	}{
		{"options", `"delivery":"async","questions":[{"title":"Which?","options":["One","Two"]}]`, true},
		{"free text", `"delivery":"async","questions":[{"title":"Your thoughts?","options":[]}]`, true},
		{"missing options", `"delivery":"async","questions":[{"title":"Your thoughts?"}]`, true},
		{"empty title", `"delivery":"async","questions":[{"title":" ","options":[]}]`, false},
		{"bad option", `"delivery":"async","questions":[{"title":"Which?","options":[4]}]`, false},
		{"normal", `"text":"Hello"`, false},
		{"not async", `"questions":[{"title":"Which?","options":[]}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := NewTranslator("inst-1")
			frame := []byte(`{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"id":"item","type":"agentMessage",` + tc.item + `}}}`)
			result, err := tr.ObserveServer(frame)
			if err != nil || len(result.Events) != 1 {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			event := result.Events[0]
			if !tc.want {
				if event.Kind != agentproto.EventItemCompleted {
					t.Fatalf("unexpected event: %+v", event)
				}
				return
			}
			if event.Kind != agentproto.EventRequestStarted || event.RequestPrompt.ResponseMode != agentproto.RequestResponseModeConversationInput {
				t.Fatalf("unexpected event: %+v", event)
			}
			q := event.RequestPrompt.Questions[0]
			if q.ID != "question-1" || !q.AllowOther || !q.DirectResponse {
				t.Fatalf("question=%+v", q)
			}
			repeat, err := tr.ObserveServer(frame)
			if err != nil || len(repeat.Events) != 0 {
				t.Fatalf("duplicate reopened question: %+v, %v", repeat, err)
			}
			if len(event.Metadata["questions"].([]map[string]any)) != 1 {
				t.Fatalf("question metadata missing: %+v", event.Metadata)
			}
		})
	}
}

func TestAsyncQuestionsKeepSideSessionTextDelivery(t *testing.T) {
	tr := NewTranslator("inst-1")
	tr.sideThreads["thread"] = "side-1"
	result, err := tr.ObserveServer([]byte(`{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"id":"item","type":"agentMessage","text":"Which?","delivery":"async","questions":[{"title":"Which?","options":["One","Two"]}]}}}`))
	if err != nil || len(result.Events) != 1 || result.Events[0].Kind != agentproto.EventItemCompleted || result.Events[0].SideSessionID != "side-1" {
		t.Fatalf("side message entered main conversation bridge: %+v %v", result, err)
	}
}
