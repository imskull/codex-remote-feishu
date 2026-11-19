package wrapper

import (
	"testing"
	"time"

	"github.com/kxn/codex-remote-feishu/internal/core/agentproto"
)

func TestWrapperClaudeStopsYieldedBashAndAcceptsNextPrompt(t *testing.T) {
	server, eventsCh, ackCh, stdout, stderr, done := startWrapperClaudeRuntimeTestApp(t, "background-interrupt")
	send := func(command agentproto.Command) {
		t.Helper()
		if err := server.SendCommand("inst-claude-runtime", command); err != nil {
			t.Fatal(err)
		}
	}
	send(agentproto.Command{CommandID: "first", Kind: agentproto.CommandPromptSend,
		Prompt: agentproto.Prompt{Inputs: []agentproto.Input{{Type: agentproto.InputText, Text: "Wait in background"}}}})
	var threadID, turnID string
	waitForEvent(t, eventsCh, 10*time.Second, func(events []agentproto.Event) bool {
		for _, event := range events {
			if event.Kind == agentproto.EventTurnStarted {
				threadID, turnID = event.ThreadID, event.TurnID
			}
			if event.Kind == agentproto.EventTurnCompleted {
				t.Fatal("background yield unexpectedly completed")
			}
			if event.Kind == agentproto.EventThreadTokenUsageUpdated {
				return true
			}
		}
		return false
	}, stdout, stderr, done)
	send(agentproto.Command{CommandID: "stop", Kind: agentproto.CommandTurnInterrupt, Target: agentproto.Target{ThreadID: threadID, TurnID: turnID}})
	waitForObservedEvents(t, eventsCh, 10*time.Second, stdout, stderr, done, func(event agentproto.Event) bool {
		return event.Kind == agentproto.EventTurnCompleted && event.TurnID == turnID && event.Status == "interrupted"
	})
	waitForAck(t, ackCh, 5*time.Second, func(ack agentproto.CommandAck) bool {
		return ack.CommandID == "stop" && ack.Accepted
	}, stdout, stderr, done)
	send(agentproto.Command{CommandID: "next", Kind: agentproto.CommandPromptSend, Target: agentproto.Target{ThreadID: threadID},
		Prompt: agentproto.Prompt{Inputs: []agentproto.Input{{Type: agentproto.InputText, Text: "Next request"}}}})
	waitForObservedEvents(t, eventsCh, 10*time.Second, stdout, stderr, done, func(event agentproto.Event) bool {
		return event.Kind == agentproto.EventTurnCompleted && event.CommandID == "next" && event.TurnID != turnID && event.Status == "completed"
	})
}
