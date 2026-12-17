package projector

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/frontstagecontract"
)

func TestRequestFormContainerName(t *testing.T) {
	for _, size := range []int{99, 100, 101, 300} {
		identity := strings.Repeat("a", size-len("request_form_"))
		got := requestFormContainerName(identity)
		if len(got) > 100 || got != requestFormContainerName(identity) {
			t.Fatalf("invalid or unstable name: %q", got)
		}
		if size <= 100 && got != "request_form_"+identity {
			t.Fatalf("short name changed: %q", got)
		}
		if got == requestFormContainerName(identity+"b") {
			t.Fatal("distinct identities share name")
		}
	}
}

func TestLongAsyncRequestFormNames(t *testing.T) {
	id := "async-question:WyIwMWEyODI5Yi05YTk4LTc0MjItYTRjYS0xZjE4NTFiY2M3ZTMiLCIwMWEyODI5Yi1hZjNlLTcyNjAtOTI5OS01ZWM0YjZlZTYyZjAiLCJjYWxsXzZmNjJkOTM1NzAwNzQ5MWI4Mzc5ZDQyNDQ1OTU4YzhiIl0"
	prompt := control.FeishuRequestView{
		RequestID: id, RequestRevision: 7, ActionPolicy: frontstagecontract.ActionPolicyInteractive,
		Questions:      []control.RequestPromptQuestion{{ID: "question-1", Question: "Answer?"}},
		StructuredForm: &control.RequestPromptStructuredForm{},
	}
	question := requestPromptFormElement(prompt, "lifecycle")
	structured := requestPromptStructuredFormElement(prompt, "lifecycle")
	for label, form := range map[string]map[string]any{"question": question, "structured": structured} {
		name, ok := form["name"].(string)
		if !ok || len(name) > 100 || len(name) == 0 {
			t.Fatalf("%s invalid form name: %v", label, form)
		}
		encoded, err := json.Marshal(form)
		if err != nil {
			t.Fatal(err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		var inspect func(any)
		foundCallback, foundInput := false, false
		inspect = func(node any) {
			switch node := node.(type) {
			case map[string]any:
				if node["tag"] == "input" {
					foundInput = true
					if node["name"] != "question-1" {
						t.Fatalf("input identity changed: %v", node)
					}
				}
				if node["request_id"] != nil {
					foundCallback = true
					if node["request_id"] != id || node["request_revision"] != float64(7) || node["daemon_lifecycle_id"] != "lifecycle" {
						t.Fatalf("callback identity changed: %v", node)
					}
					if label == "question" && node["field_name"] != "question-1" {
						t.Fatalf("callback field changed: %v", node)
					}
				}
				for _, child := range node {
					inspect(child)
				}
			case []any:
				for _, child := range node {
					inspect(child)
				}
			}
		}
		inspect(decoded)
		if !foundCallback || (label == "question" && !foundInput) {
			t.Fatalf("%s missing callback/input", label)
		}
	}
	if question["name"] == structured["name"] {
		t.Fatal("form paths share name")
	}
}
