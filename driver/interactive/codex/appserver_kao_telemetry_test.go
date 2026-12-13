package codex

import (
	core "github.com/godeps/goagent/driver/interactive/support"
	"testing"
)

func TestAppServerTerminalScopedThreadTelemetry(t *testing.T) {
	s := &appServerSession{events: make(chan core.Event, 8), currentTurn: "turn-1", model: "requested"}
	s.threadID.Store("thread-1")
	s.applyThreadRuntimeState("", "reported", nil)
	send := func(thread, turn string, input, output int) {
		s.handleNotification("thread/tokenUsage/updated", notificationProbe(t, map[string]any{
			"threadId": thread, "turnId": turn, "tokenUsage": map[string]any{
				"total": map[string]any{"inputTokens": input, "outputTokens": output, "totalTokens": input + output},
				"last":  map[string]any{"inputTokens": 10, "outputTokens": 2, "totalTokens": 12}, "modelContextWindow": 100000,
			},
		}))
	}
	send("thread-1", "turn-1", 100, 20)
	send("thread-1", "turn-1", 300, 70)
	send("thread-1", "turn-1", 100, 20)
	send("foreign", "turn-1", 999, 999)
	send("thread-1", "foreign", 888, 888)
	send("", "turn-1", 777, 777)
	if !s.finishTurn("turn-1", nil) {
		t.Fatal("turn did not finish")
	}
	result := <-s.events
	if result.Metadata["thread_model"] != "reported" || result.Metadata["thread_input_tokens"] != 300 || result.Metadata["thread_output_tokens"] != 70 || result.Metadata["thread_total_tokens"] != 370 || result.Metadata["thread_usage_source"] != "thread/tokenUsage/updated" || result.Metadata["turn_id"] != "turn-1" {
		t.Fatalf("invalid terminal metadata %#v", result.Metadata)
	}
	if result.InputTokens != 0 || result.OutputTokens != 0 {
		t.Fatal("thread totals mislabeled as per-turn usage")
	}
	s.beginObservedTurn("turn-2")
	if !s.finishTurn("turn-2", nil) {
		t.Fatal("second turn did not finish")
	}
	result = <-s.events
	if _, ok := result.Metadata["thread_total_tokens"]; ok {
		t.Fatal("stale turn usage published")
	}
}

func TestAppServerTerminalDoesNotClaimRequestedModel(t *testing.T) {
	s := &appServerSession{events: make(chan core.Event, 2), currentTurn: "turn-1", model: "requested"}
	s.threadID.Store("thread-1")
	s.applyThreadRuntimeState("", "", nil)
	s.finishTurn("turn-1", nil)
	result := <-s.events
	if _, ok := result.Metadata["thread_model"]; ok {
		t.Fatal("requested model claimed as reported")
	}
}
