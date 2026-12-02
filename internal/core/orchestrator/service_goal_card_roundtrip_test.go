package orchestrator

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	gatewaypkg "github.com/kxn/codex-remote-feishu/internal/adapter/feishu/gateway"
	"github.com/kxn/codex-remote-feishu/internal/adapter/feishu/projector"
	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/eventcontract"
)

const goalRoundtripCardMessageID = "om-goal-card"

// goalCardCallbacks renders a goal page exactly as the Feishu projector does
// and returns the callback payload of every button that reached the card.
func goalCardCallbacks(t *testing.T, page *control.FeishuPageView) map[string]map[string]any {
	t.Helper()
	if page == nil {
		t.Fatal("no goal page to render")
	}
	raw, err := json.Marshal(projector.PageElementsWithOptions(control.NormalizeFeishuPageView(*page), "lifecycle-1", projector.PageRenderOptions{}))
	if err != nil {
		t.Fatal(err)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	callbacks := map[string]map[string]any{}
	var walk func(node any)
	walk = func(node any) {
		switch current := node.(type) {
		case []any:
			for _, child := range current {
				walk(child)
			}
		case map[string]any:
			if current["tag"] == "button" {
				label := ""
				if text, ok := current["text"].(map[string]any); ok {
					label, _ = text["content"].(string)
				}
				if behaviors, ok := current["behaviors"].([]any); ok && len(behaviors) != 0 {
					if behavior, ok := behaviors[0].(map[string]any); ok {
						if value, ok := behavior["value"].(map[string]any); ok && label != "" {
							callbacks[label] = value
						}
					}
				}
			}
			for _, child := range current {
				walk(child)
			}
		}
	}
	walk(tree)
	return callbacks
}

func goalCardLabels(callbacks map[string]map[string]any) string {
	labels := make([]string, 0, len(callbacks))
	for label := range callbacks {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	return strings.Join(labels, "|")
}

// pressGoalCard feeds a rendered callback payload through the real gateway
// parser and applies the resulting action.
func pressGoalCard(t *testing.T, svc *Service, surfaceID string, callbacks map[string]map[string]any, label string, formValue map[string]any) []eventcontract.Event {
	t.Helper()
	value, ok := callbacks[label]
	if !ok {
		t.Fatalf("button %q is not on the rendered card; rendered: %s", label, goalCardLabels(callbacks))
	}
	userID := "user-1"
	action, ok := gatewaypkg.ParseCardActionTriggerEvent(
		gatewaypkg.RoutingEnv{SurfaceForCardAction: func(gatewaypkg.CardActionSurfaceLookup) string { return surfaceID }},
		&larkcallback.CardActionTriggerEvent{Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{UserID: &userID},
			Action:   &larkcallback.CallBackAction{Value: value, FormValue: formValue},
			Context:  &larkcallback.Context{OpenChatID: "chat-1", OpenMessageID: goalRoundtripCardMessageID},
		}},
	)
	if !ok {
		t.Fatalf("gateway rejected the %q callback payload %#v", label, value)
	}
	events := svc.ApplySurfaceAction(action)
	for _, event := range events {
		if event.Notice != nil && event.Notice.Code == "command_entry_expired" {
			t.Fatalf("fresh %q button was rejected as a stale entry: %s", label, event.Notice.Text)
		}
	}
	return events
}

func codexGoalStatusCard(t *testing.T) (*Service, string, map[string]map[string]any) {
	t.Helper()
	svc, surfaceID, instanceID := goalInterlockTestSetup(t)
	get := findAgentCommand(svc.ApplySurfaceAction(control.Action{
		Kind:             control.ActionGoalCommand,
		SurfaceSessionID: surfaceID,
		ChatID:           "chat-1",
		ActorUserID:      "user-1",
		MessageID:        "om-user-text",
		Text:             "/goal",
	}), agentproto.CommandThreadGoalGet)
	if get == nil {
		t.Fatal("expected goal get command")
	}
	page := findPageEvent(svc.ApplyAgentEvent(instanceID, agentproto.Event{
		Kind:       agentproto.EventThreadGoalCommandResult,
		CommandID:  get.CommandID,
		ThreadID:   "thread-1",
		ThreadGoal: &agentproto.ThreadGoalUpdate{ThreadID: "thread-1", Objective: "ship it", Status: "active"},
	}))
	return svc, surfaceID, goalCardCallbacks(t, page)
}

func TestCodexGoalCardButtonsRenderAndDispatch(t *testing.T) {
	t.Run("status card offers every control", func(t *testing.T) {
		_, _, callbacks := codexGoalStatusCard(t)
		if got, want := goalCardLabels(callbacks), "刷新|暂停|清除|编辑"; got != want {
			t.Fatalf("rendered status buttons = %q, want %q", got, want)
		}
	})
	t.Run("pause patches the pressed card", func(t *testing.T) {
		svc, surfaceID, callbacks := codexGoalStatusCard(t)
		events := pressGoalCard(t, svc, surfaceID, callbacks, "暂停", nil)
		pause := findAgentCommand(events, agentproto.CommandThreadGoalSet)
		if pause == nil || pause.Goal.Status != "paused" {
			t.Fatalf("expected pause command, got %#v", pause)
		}
		if loading := findPageEvent(events); loading == nil || loading.MessageID != goalRoundtripCardMessageID || !loading.Patchable {
			t.Fatalf("expected loading state on the pressed card, got %#v", loading)
		}
	})
	t.Run("refresh", func(t *testing.T) {
		svc, surfaceID, callbacks := codexGoalStatusCard(t)
		if findAgentCommand(pressGoalCard(t, svc, surfaceID, callbacks, "刷新", nil), agentproto.CommandThreadGoalGet) == nil {
			t.Fatal("expected refresh to query the goal")
		}
	})
	t.Run("clear asks then clears", func(t *testing.T) {
		svc, surfaceID, callbacks := codexGoalStatusCard(t)
		confirm := goalCardCallbacks(t, findPageEvent(pressGoalCard(t, svc, surfaceID, callbacks, "清除", nil)))
		if got, want := goalCardLabels(confirm), "取消|确认清除"; got != want {
			t.Fatalf("rendered confirm buttons = %q, want %q", got, want)
		}
		if findAgentCommand(pressGoalCard(t, svc, surfaceID, confirm, "确认清除", nil), agentproto.CommandThreadGoalClear) == nil {
			t.Fatal("expected confirmed clear to reach Codex")
		}
	})
	t.Run("edit form submits a new objective", func(t *testing.T) {
		svc, surfaceID, callbacks := codexGoalStatusCard(t)
		form := goalCardCallbacks(t, findPageEvent(pressGoalCard(t, svc, surfaceID, callbacks, "编辑", nil)))
		set := findAgentCommand(pressGoalCard(t, svc, surfaceID, form, "更新", map[string]any{"command_args": "ship it faster"}), agentproto.CommandThreadGoalSet)
		if set == nil || set.Goal.Objective != "ship it faster" {
			t.Fatalf("expected edited objective, got %#v", set)
		}
	})
}

func claudeGoalHomeCard(t *testing.T) (*Service, string, map[string]map[string]any) {
	t.Helper()
	svc, surface := claudeGoalTestSetup(t)
	page := findPageEvent(svc.ApplySurfaceAction(claudeGoalAction(surface, "/goal")))
	return svc, surface.SurfaceSessionID, goalCardCallbacks(t, page)
}

func claudeGoalNativePrompt(t *testing.T, events []eventcontract.Event) string {
	t.Helper()
	command := findPromptSendCommand(events)
	if command == nil || len(command.Prompt.Inputs) != 1 {
		t.Fatalf("expected one native prompt, got %#v", command)
	}
	assertNoCodexGoalRPC(t, events)
	return command.Prompt.Inputs[0].Text
}

func TestClaudeGoalCardButtonsRenderAndDispatch(t *testing.T) {
	t.Run("control card offers every control", func(t *testing.T) {
		_, _, callbacks := claudeGoalHomeCard(t)
		if got, want := goalCardLabels(callbacks), "创建 Goal|查看状态|清除"; got != want {
			t.Fatalf("rendered control buttons = %q, want %q", got, want)
		}
	})
	t.Run("create opens the form and submits the condition", func(t *testing.T) {
		svc, surfaceID, callbacks := claudeGoalHomeCard(t)
		formPage := findPageEvent(pressGoalCard(t, svc, surfaceID, callbacks, "创建 Goal", nil))
		if formPage == nil || findCommandForm(formPage) == nil {
			t.Fatalf("expected the create form, got %#v", formPage)
		}
		form := goalCardCallbacks(t, formPage)
		events := pressGoalCard(t, svc, surfaceID, form, "创建", map[string]any{"command_args": "all tests pass"})
		if got := claudeGoalNativePrompt(t, events); got != "/goal all tests pass" {
			t.Fatalf("native prompt = %q", got)
		}
		ack := findPageEvent(events)
		if ack == nil || ack.StatusKind != "info" || !containsSectionLine(ack, "all tests pass") {
			t.Fatalf("expected the form card to become an acknowledgement, got %#v", ack)
		}
	})
	t.Run("form cancel returns to the control card", func(t *testing.T) {
		svc, surfaceID, callbacks := claudeGoalHomeCard(t)
		form := goalCardCallbacks(t, findPageEvent(pressGoalCard(t, svc, surfaceID, callbacks, "创建 Goal", nil)))
		events := pressGoalCard(t, svc, surfaceID, form, "取消", nil)
		if findPromptSendCommand(events) != nil {
			t.Fatal("cancel must not send anything to Claude")
		}
		if got, want := goalCardLabels(goalCardCallbacks(t, findPageEvent(events))), "创建 Goal|查看状态|清除"; got != want {
			t.Fatalf("cancel landed on buttons %q, want %q", got, want)
		}
	})
	t.Run("status", func(t *testing.T) {
		svc, surfaceID, callbacks := claudeGoalHomeCard(t)
		if got := claudeGoalNativePrompt(t, pressGoalCard(t, svc, surfaceID, callbacks, "查看状态", nil)); got != "/goal" {
			t.Fatalf("native prompt = %q", got)
		}
	})
	t.Run("clear asks then clears", func(t *testing.T) {
		svc, surfaceID, callbacks := claudeGoalHomeCard(t)
		asked := pressGoalCard(t, svc, surfaceID, callbacks, "清除", nil)
		if findPromptSendCommand(asked) != nil {
			t.Fatal("clear must ask before sending anything to Claude")
		}
		confirm := goalCardCallbacks(t, findPageEvent(asked))
		if got := claudeGoalNativePrompt(t, pressGoalCard(t, svc, surfaceID, confirm, "确认清除", nil)); got != "/goal clear" {
			t.Fatalf("native prompt = %q", got)
		}
	})
}
