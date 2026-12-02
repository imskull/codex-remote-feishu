package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kxn/codex-remote-feishu/internal/adapter/feishu"
	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
)

func newGoalDeliveryApp(t *testing.T, backend agentproto.Backend) (*App, *lifecycleGateway) {
	t.Helper()
	gateway := newLifecycleGateway()
	app := New(":0", ":0", gateway, agentproto.ServerIdentity{
		PID:       42,
		StartedAt: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC),
	})
	workspaceDir := evalSymlinkForTest(t, t.TempDir())
	if backend == agentproto.BackendClaude {
		app.service.MaterializeSurfaceResume("surface-1", "app-1", "chat-1", "user-1", "normal", agentproto.BackendClaude, "", "", "")
	} else {
		app.service.MaterializeSurface("surface-1", "app-1", "chat-1", "user-1")
	}
	app.service.UpsertInstance(&state.InstanceRecord{
		InstanceID:    "inst-1",
		DisplayName:   "proj1",
		WorkspaceRoot: workspaceDir,
		WorkspaceKey:  workspaceDir,
		ShortName:     "proj1",
		Backend:       backend,
		Online:        true,
		Threads: map[string]*state.ThreadRecord{
			"thread-1": {ThreadID: "thread-1", Name: "会话1", CWD: workspaceDir, Loaded: true},
		},
	})
	for _, action := range []control.Action{
		{Kind: control.ActionAttachInstance, InstanceID: "inst-1"},
		{Kind: control.ActionUseThread, ThreadID: "thread-1"},
	} {
		action.GatewayID, action.SurfaceSessionID, action.ChatID, action.ActorUserID = "app-1", "surface-1", "chat-1", "user-1"
		app.service.ApplySurfaceAction(action)
	}
	if got := app.service.SurfaceBackend("surface-1"); got != backend {
		t.Fatalf("surface backend = %q, want %q", got, backend)
	}
	return app, gateway
}

func goalDeliveryAction(text string, fromCard bool) control.Action {
	action := control.Action{
		Kind:             control.ActionGoalCommand,
		GatewayID:        "app-1",
		SurfaceSessionID: "surface-1",
		ChatID:           "chat-1",
		ActorUserID:      "user-1",
		MessageID:        "om-user-text-1",
		Text:             text,
	}
	if fromCard {
		action.MessageID = "om-goal-card-1"
	}
	return action
}

func findGoalCardOperation(operations []feishu.Operation, contains string) *feishu.Operation {
	for i := range operations {
		if operations[i].CardTitle == "Goal" && strings.Contains(operationCardText(operations[i]), contains) {
			return &operations[i]
		}
	}
	return nil
}

// A typed `/goal` has no card of its own: the status must arrive as a new card
// with working buttons, not as a patch against the user's text message.
func TestTypedCodexGoalStatusIsSentAsNewCardWithButtons(t *testing.T) {
	app, gateway := newGoalDeliveryApp(t, agentproto.BackendCodex)
	var captured *agentproto.Command
	app.sendAgentCommand = func(_ string, command agentproto.Command) error {
		captured = &command
		return nil
	}

	handleGatewayActionForTest(context.Background(), app, goalDeliveryAction("/goal", false))
	if captured == nil || captured.Kind != agentproto.CommandThreadGoalGet {
		t.Fatalf("expected goal get dispatched, got %#v", captured)
	}
	app.handleUIEvents(context.Background(), app.service.ApplyAgentEvent("inst-1", agentproto.Event{
		Kind:       agentproto.EventThreadGoalCommandResult,
		CommandID:  captured.CommandID,
		ThreadID:   "thread-1",
		ThreadGoal: &agentproto.ThreadGoalUpdate{ThreadID: "thread-1", Objective: "完成登录流程重构", Status: "active"},
	}))

	card := findGoalCardOperation(gateway.snapshotOperations(), "完成登录流程重构")
	if card == nil {
		t.Fatalf("expected goal status card, got %#v", gateway.snapshotOperations())
	}
	if card.Kind != feishu.OperationSendCard || card.MessageID == "om-user-text-1" {
		t.Fatalf("typed goal status must be a new card, got kind=%s message=%q", card.Kind, card.MessageID)
	}
	for _, arg := range []string{"pause", "edit", "clear"} {
		if !operationHasActionValue(*card, "page_action", "action_arg", arg) {
			t.Fatalf("status card is missing the %q button: %#v", arg, card.CardElements)
		}
	}
	if !operationHasActionValue(*card, "page_local_action", "", "") {
		t.Fatalf("status card is missing the refresh button: %#v", card.CardElements)
	}
}

func TestClaudeGoalCardsUseCodexGrammarAndNativeCommands(t *testing.T) {
	t.Run("typed bare goal sends the control card", func(t *testing.T) {
		app, gateway := newGoalDeliveryApp(t, agentproto.BackendClaude)
		sent := 0
		app.sendAgentCommand = func(string, agentproto.Command) error { sent++; return nil }

		handleGatewayActionForTest(context.Background(), app, goalDeliveryAction("/goal", false))
		card := findGoalCardOperation(gateway.snapshotOperations(), "")
		if card == nil || card.Kind != feishu.OperationSendCard {
			t.Fatalf("expected a new goal control card, got %#v", gateway.snapshotOperations())
		}
		for _, arg := range []string{"new", "status", "clear"} {
			if !operationHasActionValue(*card, "page_action", "action_arg", arg) {
				t.Fatalf("control card is missing the %q button: %#v", arg, card.CardElements)
			}
		}
		if !operationHasActionValue(*card, "page_action", "catalog_backend", "claude") {
			t.Fatalf("control card buttons must carry Claude provenance: %#v", card.CardElements)
		}
		if sent != 0 {
			t.Fatalf("opening the control card sent %d commands to Claude", sent)
		}
	})

	t.Run("form submit replaces the card and queues the native command", func(t *testing.T) {
		app, _ := newGoalDeliveryApp(t, agentproto.BackendClaude)
		var prompts []string
		app.sendAgentCommand = func(_ string, command agentproto.Command) error {
			if command.Kind == agentproto.CommandPromptSend {
				for _, input := range command.Prompt.Inputs {
					prompts = append(prompts, input.Text)
				}
			}
			return nil
		}

		submit := goalDeliveryAction("/goal new all tests pass", true)
		submit.Inbound = &control.ActionInboundMeta{CardDaemonLifecycleID: app.daemonLifecycleID}
		result := handleGatewayActionForTest(context.Background(), app, submit)
		if result == nil || result.ReplaceCurrentCard == nil {
			t.Fatalf("expected the form card to be replaced, got %#v", result)
		}
		replaced := *result.ReplaceCurrentCard
		if replaced.CardTitle != "Goal" || !strings.Contains(operationCardText(replaced), "all tests pass") {
			t.Fatalf("expected acknowledgement with the submitted condition, got %q: %s", replaced.CardTitle, operationCardText(replaced))
		}
		if !operationHasActionValue(replaced, "page_action", "action_arg", "status") {
			t.Fatalf("acknowledgement card must keep the goal controls: %#v", replaced.CardElements)
		}
		if len(prompts) != 1 || prompts[0] != "/goal all tests pass" {
			t.Fatalf("native prompts = %#v, want exactly /goal all tests pass", prompts)
		}
	})

	t.Run("refused send keeps a usable control card", func(t *testing.T) {
		app, gateway := newGoalDeliveryApp(t, agentproto.BackendClaude)
		sent := 0
		app.sendAgentCommand = func(string, agentproto.Command) error { sent++; return nil }
		app.service.ApplySurfaceAction(control.Action{Kind: control.ActionDetach, GatewayID: "app-1",
			SurfaceSessionID: "surface-1", ChatID: "chat-1", ActorUserID: "user-1"})

		submit := goalDeliveryAction("/goal new all tests pass", true)
		submit.Inbound = &control.ActionInboundMeta{CardDaemonLifecycleID: app.daemonLifecycleID}
		result := handleGatewayActionForTest(context.Background(), app, submit)
		if sent != 0 {
			t.Fatalf("setup: detached surface sent %d commands", sent)
		}
		if result == nil || result.ReplaceCurrentCard == nil {
			t.Fatalf("expected the pressed card to be replaced, got %#v", result)
		}
		replaced := *result.ReplaceCurrentCard
		if replaced.CardTitle != "Goal" || !operationHasActionValue(replaced, "page_action", "action_arg", "new") {
			t.Fatalf("refused send must leave a control card with buttons, got %q: %#v", replaced.CardTitle, replaced.CardElements)
		}
		if text := operationCardText(replaced); strings.Contains(text, "all tests pass") || !strings.Contains(text, "还没有发送") {
			t.Fatalf("card must say nothing was sent and not echo the condition as submitted: %s", text)
		}
		reasonFollows := false
		for _, operation := range gateway.snapshotOperations() {
			reasonFollows = reasonFollows || (operation.CardTitle != "Goal" && strings.TrimSpace(operationCardText(operation)) != "")
		}
		if !reasonFollows {
			t.Fatalf("expected the refusal reason as a follow-up message, got %#v", gateway.snapshotOperations())
		}
	})
}
