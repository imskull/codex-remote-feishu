package orchestrator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kxn/codex-remote-feishu/internal/adapter/claude"
	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
	"github.com/kxn/codex-remote-feishu/internal/core/control"
	"github.com/kxn/codex-remote-feishu/internal/core/eventcontract"
	"github.com/kxn/codex-remote-feishu/internal/core/state"
)

func claudeGoalTestSetup(t *testing.T) (*Service, *state.SurfaceConsoleRecord) {
	t.Helper()
	now := nowForTest()
	svc := newServiceForTest(&now)
	surface := setupQueuedStartNoticeSurface(t, svc)
	surface.Backend = agentproto.BackendClaude
	svc.root.Instances["inst-1"].Backend = agentproto.BackendClaude
	return svc, surface
}

func claudeGoalAction(surface *state.SurfaceConsoleRecord, text string) control.Action {
	return control.Action{Kind: control.ActionGoalCommand, SurfaceSessionID: surface.SurfaceSessionID,
		ChatID: surface.ChatID, ActorUserID: surface.ActorUserID, MessageID: "goal-message", Text: text}
}

func claudeGoalCardAction(surface *state.SurfaceConsoleRecord, text string) control.Action {
	action := claudeGoalAction(surface, text)
	action.MessageID = "goal-card"
	action.CatalogFamilyID = control.FeishuCommandGoal
	action.CatalogVariantID = "goal.claude.normal"
	action.CatalogBackend = agentproto.BackendClaude
	action.Inbound = &control.ActionInboundMeta{CardDaemonLifecycleID: "lifecycle-1"}
	return action
}

func assertNoCodexGoalRPC(t *testing.T, events []eventcontract.Event) {
	t.Helper()
	for _, kind := range []agentproto.CommandKind{agentproto.CommandThreadGoalGet, agentproto.CommandThreadGoalSet, agentproto.CommandThreadGoalClear} {
		if findAgentCommand(events, kind) != nil {
			t.Fatalf("Claude must not use Codex goal RPC %s", kind)
		}
	}
}

func claudeGoalButtonCommands(page *control.FeishuPageView) []string {
	commands := make([]string, 0, len(page.RelatedButtons))
	for _, button := range page.RelatedButtons {
		commands = append(commands, button.CommandText)
	}
	return commands
}

// Claude accepts the same grammar as Codex; each dispatching control becomes
// one native slash command on the ordinary prompt queue.
func TestClaudeGoalMapsSharedGrammarToNativeCommand(t *testing.T) {
	for text, want := range map[string]string{
		"/goal status": "/goal",
		"/goal new all tests pass\nand lint is clean": "/goal all tests pass\nand lint is clean",
		"/goal edit tests pass":                       "/goal tests pass",
		"/goal clear --confirm":                       "/goal clear",
		"/goal new output includes [耸肩摊手]":            "/goal output includes [耸肩摊手]",
		"/goal new output includes [什么？] and [耸肩摊手]":  "/goal output includes [什么？] and [耸肩摊手]",
	} {
		t.Run(text, func(t *testing.T) {
			svc, surface := claudeGoalTestSetup(t)
			parsed, ok := control.ResolveFeishuTextCommand(control.CatalogContext{Backend: agentproto.BackendClaude, ProductMode: "normal"}, text)
			if !ok || parsed.Action.Kind != control.ActionGoalCommand {
				t.Fatalf("Claude goal was not resolved: %q", text)
			}
			action := claudeGoalAction(surface, parsed.Action.Text)
			events := svc.ApplySurfaceAction(action)
			command := findPromptSendCommand(events)
			if command == nil || command.Target.ThreadID != "thread-1" {
				t.Fatalf("expected a prompt to the selected Claude thread, got %d events", len(events))
			}
			if len(command.Prompt.Inputs) != 1 || command.Prompt.Inputs[0].Type != agentproto.InputText || command.Prompt.Inputs[0].Text != want {
				t.Fatalf("native goal command = %#v, want %q", command.Prompt.Inputs, want)
			}
			if page := findPageEvent(events); page != nil {
				t.Fatalf("typed command has no card to replace, got %#v", page)
			}
			assertNoCodexGoalRPC(t, events)
		})
	}
}

func TestClaudeGoalCardsOpenWithoutDispatching(t *testing.T) {
	type expectation struct {
		title      string
		statusKind string
		form       string
		buttons    []string
	}
	home := []string{"/goal new", "/goal status", "/goal clear"}
	for text, want := range map[string]expectation{
		"":                         {title: "Goal", buttons: home},
		"/goal":                    {title: "Goal", buttons: home},
		"/goal new":                {title: "创建 Goal", form: "/goal new"},
		"/goal edit":               {title: "编辑 Goal", form: "/goal edit"},
		"/goal clear":              {title: "清除 Goal", buttons: []string{"/goal clear --confirm", "/goal"}},
		"/goal pause":              {title: "Goal", statusKind: "error", buttons: home},
		"/goal resume":             {title: "Goal", statusKind: "error", buttons: home},
		"/goal all tests pass":     {title: "Goal", statusKind: "info", buttons: home},
		"/goal new x --budget 100": {title: "Goal", statusKind: "error", buttons: home},
		"/goal new x --budget=100": {title: "Goal", statusKind: "error", buttons: home},
		"/goal new Cancel":         {title: "Goal", statusKind: "error", buttons: home},
		"/goal edit clear":         {title: "Goal", statusKind: "error", buttons: home},
	} {
		t.Run(text, func(t *testing.T) {
			svc, surface := claudeGoalTestSetup(t)
			events := svc.ApplySurfaceAction(claudeGoalAction(surface, text))
			if findPromptSendCommand(events) != nil || len(surface.QueuedQueueItemIDs) != 0 || surface.ActiveQueueItemID != "" {
				t.Fatal("opening a goal card must not send anything to Claude")
			}
			assertNoCodexGoalRPC(t, events)
			page := findPageEvent(events)
			if page == nil || page.Title != want.title {
				t.Fatalf("expected page %q, got %#v", want.title, page)
			}
			if page.MessageID != "" || page.Patchable {
				t.Fatalf("synchronous goal card must not bind a patch target, got %q", page.MessageID)
			}
			if want.form != "" {
				form := findCommandForm(page)
				if form == nil || form.CommandText != want.form || form.Field.Name != "command_args" || form.Field.DefaultValue != "" {
					t.Fatalf("expected empty %q form, got %#v", want.form, form)
				}
				if containsSectionLine(page, "--budget") {
					t.Fatal("Claude form must not offer a token budget")
				}
				return
			}
			if page.StatusKind != want.statusKind || (want.statusKind != "" && strings.TrimSpace(page.StatusText) == "") {
				t.Fatalf("status = %q %q, want kind %q", page.StatusKind, page.StatusText, want.statusKind)
			}
			if got := claudeGoalButtonCommands(page); strings.Join(got, "|") != strings.Join(want.buttons, "|") {
				t.Fatalf("buttons = %#v, want %#v", got, want.buttons)
			}
		})
	}
}

// A form submit or button press comes from a card: it replaces that card with
// the control card and still queues the native command.
func TestClaudeGoalCardSubmitReplacesCardAndDispatches(t *testing.T) {
	for text, want := range map[string]struct{ native, body string }{
		"/goal new tests pass":  {native: "/goal tests pass", body: "tests pass"},
		"/goal clear --confirm": {native: "/goal clear"},
		"/goal status":          {native: "/goal"},
	} {
		t.Run(text, func(t *testing.T) {
			svc, surface := claudeGoalTestSetup(t)
			events := svc.ApplySurfaceAction(claudeGoalCardAction(surface, text))
			command := findPromptSendCommand(events)
			if command == nil || len(command.Prompt.Inputs) != 1 || command.Prompt.Inputs[0].Text != want.native {
				t.Fatalf("expected native %q, got %#v", want.native, command)
			}
			page := findPageEvent(events)
			if page == nil || page.Title != "Goal" || page.StatusKind != "info" || strings.TrimSpace(page.StatusText) == "" {
				t.Fatalf("expected acknowledgement on the control card, got %#v", page)
			}
			if len(page.RelatedButtons) != 3 {
				t.Fatalf("acknowledgement card must keep the goal controls, got %#v", page.RelatedButtons)
			}
			if want.body != "" && !containsSectionLine(page, want.body) {
				t.Fatalf("expected submitted condition on card, got %#v", page.BodySections)
			}
		})
	}
}

func TestClaudeGoalCanStartPreparedNewThread(t *testing.T) {
	svc, surface := claudeGoalTestSetup(t)
	svc.ApplySurfaceAction(control.Action{Kind: control.ActionNewThread, SurfaceSessionID: surface.SurfaceSessionID,
		ChatID: surface.ChatID, ActorUserID: surface.ActorUserID})
	events := svc.ApplySurfaceAction(claudeGoalAction(surface, "/goal new tests pass"))
	command := findPromptSendCommand(events)
	if command == nil || command.Target.ThreadID != "" || len(command.Prompt.Inputs) != 1 || command.Prompt.Inputs[0].Text != "/goal tests pass" {
		t.Fatalf("expected goal as the new session's first input, got %#v", command)
	}
}

func TestClaudeGoalReplayedInputPreservesLiteralDetourMarkers(t *testing.T) {
	svc, surface := claudeGoalTestSetup(t)
	action := claudeGoalAction(surface, "/goal output includes [什么？] and [耸肩摊手]")
	// Pending input replay uses the ordinary text action after runtime launch,
	// carrying the native command that was already queued.
	action.Kind = control.ActionTextMessage
	command := findPromptSendCommand(svc.ApplySurfaceAction(action))
	if command == nil || command.Target.ThreadID != "thread-1" || len(command.Prompt.Inputs) != 1 || command.Prompt.Inputs[0].Text != action.Text {
		t.Fatalf("replayed native goal must retain its condition and target: %#v", command)
	}
}

func TestClaudeGoalPreservesStagedInputsAndRequestCapture(t *testing.T) {
	for _, blocker := range []string{"image", "file", "capture", "helper"} {
		for _, card := range []bool{false, true} {
			name := blocker + "/typed"
			if card {
				name = blocker + "/card"
			}
			t.Run(name, func(t *testing.T) {
				svc, surface := claudeGoalTestSetup(t)
				switch blocker {
				case "image":
					surface.StagedImages = map[string]*state.StagedImageRecord{"image": {State: state.ImageStaged, ActorUserID: surface.ActorUserID}}
				case "file":
					surface.StagedFiles = map[string]*state.StagedFileRecord{"file": {State: state.FileStaged, ActorUserID: surface.ActorUserID, LocalPath: "reference.txt"}}
				case "capture":
					surface.ActiveRequestCapture = &state.RequestCaptureRecord{}
				case "helper":
					svc.root.Instances["inst-1"].Threads["thread-1"].TrafficClass = agentproto.TrafficClassInternalHelper
				}
				action := claudeGoalAction(surface, "/goal clear --confirm")
				if card {
					action = claudeGoalCardAction(surface, "/goal clear --confirm")
				}
				events := svc.ApplySurfaceAction(action)
				if findPromptSendCommand(events) != nil || len(surface.QueuedQueueItemIDs) != 0 || len(events) == 0 {
					t.Fatalf("blocked goal must return feedback without dispatching, got %d events", len(events))
				}
				page := findPageEvent(events)
				if card && blocker != "helper" {
					// The pressed card must stay a usable control card that states the reason.
					if page == nil || page.StatusKind != "error" || strings.TrimSpace(page.StatusText) == "" || len(page.RelatedButtons) != 3 {
						t.Fatalf("blocked card action must keep the control card with the reason, got %#v", page)
					}
					if len(page.BodySections) != 1 {
						t.Fatalf("blocked card action must not show a submitted condition, got %#v", page.BodySections)
					}
				} else if page != nil {
					t.Fatalf("blocked goal must not open or acknowledge on a card, got %#v", page)
				}
				if blocker == "image" && surface.StagedImages["image"].State != state.ImageStaged {
					t.Fatal("goal consumed staged image")
				}
				if blocker == "file" && surface.StagedFiles["file"].State != state.FileStaged {
					t.Fatal("goal consumed staged file")
				}
				if blocker == "capture" && surface.ActiveRequestCapture == nil {
					t.Fatal("goal consumed request feedback")
				}
			})
		}
	}
}

// The prompt path has refusals of its own. A card must never claim the command
// reached Claude when it did not, and must keep its controls for a retry.
func TestClaudeGoalCardDoesNotAcknowledgeARefusedSend(t *testing.T) {
	for _, text := range []string{"/goal new all tests pass", "/goal clear --confirm", "/goal status"} {
		t.Run(text, func(t *testing.T) {
			svc, surface := claudeGoalTestSetup(t)
			svc.ApplySurfaceAction(control.Action{Kind: control.ActionDetach, SurfaceSessionID: surface.SurfaceSessionID,
				ChatID: surface.ChatID, ActorUserID: surface.ActorUserID})
			if surface.AttachedInstanceID != "" {
				t.Fatalf("setup: surface still attached to %q", surface.AttachedInstanceID)
			}
			events := svc.ApplySurfaceAction(claudeGoalCardAction(surface, text))
			if findPromptSendCommand(events) != nil || len(surface.QueueItems) != 0 {
				t.Fatal("setup: a detached surface must not send the goal command")
			}
			page := findPageEvent(events)
			if page == nil || page.StatusKind != "error" || len(page.RelatedButtons) != 3 {
				t.Fatalf("expected the control card to say nothing was sent, got %#v", page)
			}
			if containsSectionLine(page, "all tests pass") {
				t.Fatalf("refused send must not be shown as submitted, got %#v", page.BodySections)
			}
			explained := false
			for _, event := range events {
				explained = explained || event.Notice != nil
			}
			if !explained {
				t.Fatal("expected the prompt path's own reason to follow the card")
			}
		})
	}
}

func TestClaudeNativeGoalLoopKeepsQueueUntilFinalResult(t *testing.T) {
	svc, surface := claudeGoalTestSetup(t)
	tr := claude.NewTranslator("inst-1")
	var projected []eventcontract.Event
	observe := func(frame string) []eventcontract.Event {
		t.Helper()
		result, err := tr.ObserveServer([]byte(frame))
		if err != nil {
			t.Fatal(err)
		}
		var events []eventcontract.Event
		for _, event := range result.Events {
			events = append(events, svc.ApplyAgentEvent("inst-1", event)...)
		}
		projected = append(projected, events...)
		return events
	}
	observe(`{"type":"system","subtype":"init","session_id":"thread-1","permissionMode":"default"}`)
	command := findPromptSendCommand(svc.ApplySurfaceAction(claudeGoalAction(surface, "/goal new response contains GOAL_PROBE_OK")))
	if command == nil {
		t.Fatal("expected goal dispatch")
	}
	frames, err := tr.TranslateCommand(*command)
	if err != nil {
		t.Fatal(err)
	}
	var native map[string]any
	if err := json.Unmarshal(frames[len(frames)-1], &native); err != nil {
		t.Fatal(err)
	}
	if native["message"].(map[string]any)["content"] != "/goal response contains GOAL_PROBE_OK" {
		t.Fatalf("wrong native prompt: %#v", native)
	}
	// Claude 2.1.322 emits this synthetic acknowledgement without a result.
	observe(`{"type":"assistant","local_command_run":{"command":"goal","args":"response contains GOAL_PROBE_OK"},"message":{"id":"ack","model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"Goal set: response contains GOAL_PROBE_OK"}]}}`)
	queued := svc.ApplySurfaceAction(control.Action{Kind: control.ActionTextMessage, SurfaceSessionID: surface.SurfaceSessionID,
		ChatID: surface.ChatID, ActorUserID: surface.ActorUserID, MessageID: "next-message", Text: "next task"})
	if findPromptSendCommand(queued) != nil {
		t.Fatal("goal acknowledgement released queued input")
	}
	// Main-model responses and evaluator retries remain inside the same runtime result.
	events := observe(`{"type":"assistant","message":{"id":"answer","role":"assistant","content":[{"type":"text","text":"GOAL_PROBE_OK"}]}}`)
	if findPromptSendCommand(events) != nil || surface.ActiveQueueItemID == "" {
		t.Fatal("assistant response released goal ownership before result")
	}
	finished := observe(`{"type":"result","subtype":"success","local_command":"goal","result":"GOAL_PROBE_OK","num_turns":1,"is_error":false}`)
	if findPromptSendCommand(finished) == nil {
		t.Fatal("final native result did not release queued input")
	}
	finals := 0
	for _, event := range projected {
		if event.Kind == eventcontract.KindBlockCommitted && event.Block != nil && event.Block.Text == "GOAL_PROBE_OK" {
			finals++
			if !event.Block.Final || event.SurfaceSessionID != surface.SurfaceSessionID {
				t.Fatalf("goal final response lacks destination: %#v", event)
			}
		}
	}
	if finals != 1 {
		t.Fatalf("expected exactly one goal final response, got %d", finals)
	}
}
