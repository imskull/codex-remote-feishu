package codex

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
)

// Async questions are conversation input invitations, never JSON-RPC requests.
func (t *Translator) asyncQuestionEvent(threadID, turnID, itemID string, item map[string]any) (agentproto.Event, bool) {
	// Side sessions own a separate command queue and turn lifecycle. Preserve
	// their existing text delivery until that lane has a conversation bridge.
	if t.sideThreads[threadID] != "" {
		return agentproto.Event{}, false
	}
	if item["delivery"] != "async" || threadID == "" || turnID == "" || itemID == "" {
		return agentproto.Event{}, false
	}
	raw, ok := item["questions"].([]any)
	if !ok || len(raw) == 0 {
		return agentproto.Event{}, false
	}
	questions := make([]agentproto.RequestQuestion, 0, len(raw))
	for i, value := range raw {
		q, ok := value.(map[string]any)
		if !ok {
			return agentproto.Event{}, false
		}
		title, ok := q["title"].(string)
		if !ok || strings.TrimSpace(title) == "" {
			return agentproto.Event{}, false
		}
		question := agentproto.RequestQuestion{ID: fmt.Sprintf("question-%d", i+1), Question: title, AllowOther: true, DirectResponse: true}
		if options, exists := q["options"]; exists && options != nil {
			list, ok := options.([]any)
			if !ok {
				return agentproto.Event{}, false
			}
			for _, option := range list {
				label, ok := option.(string)
				if !ok || strings.TrimSpace(label) == "" {
					return agentproto.Event{}, false
				}
				question.Options = append(question.Options, agentproto.RequestQuestionOption{Label: label})
			}
		}
		questions = append(questions, question)
	}
	identity, _ := json.Marshal([]string{threadID, turnID, itemID})
	event := agentproto.Event{
		Kind: agentproto.EventRequestStarted, ThreadID: threadID, TurnID: turnID, ItemID: itemID,
		RequestID: "async-question:" + base64.RawURLEncoding.EncodeToString(identity), Status: "pending",
		TrafficClass: t.trafficClassForTurn(threadID, turnID), Initiator: t.initiatorForTurn(threadID, turnID),
		RequestPrompt: &agentproto.RequestPrompt{Type: agentproto.RequestTypeRequestUserInput, RawType: "request_user_input_async", ResponseMode: agentproto.RequestResponseModeConversationInput, ItemID: itemID, Questions: questions},
	}
	event.Metadata = extractRequestMetadata("request_user_input_async", nil, event.RequestPrompt)
	return event, true
}
