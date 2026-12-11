package pi

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	core "github.com/godeps/goagent/driver/interactive/support"
)

// Run the test executable as a fake Pi peer, exercising the real subprocess,
// JSONL reader, and session lifecycle without installing Pi or calling a model.
// These are Pi's documented distinctions: prompt starts an idle agent, a busy
// prompt needs streamingBehavior, and raw steer only queues when idle.
func TestPiRPCSteeringHelperProcess(t *testing.T) {
	if os.Getenv("CC_CONNECT_PI_STEERING_HELPER") != "1" {
		return
	}
	decoder := json.NewDecoder(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	emit := func(event map[string]any) {
		if err := encoder.Encode(event); err != nil {
			os.Exit(2)
		}
	}
	text := func(content string) {
		emit(map[string]any{
			"type":                  "message_update",
			"assistantMessageEvent": map[string]any{"type": "text_delta", "delta": content},
		})
	}
	busy := false
	var queued []string
	for {
		var command struct {
			ID                string `json:"id"`
			Type              string `json:"type"`
			Message           string `json:"message"`
			StreamingBehavior string `json:"streamingBehavior"`
		}
		if err := decoder.Decode(&command); err != nil {
			if err != io.EOF {
				os.Exit(2)
			}
			os.Exit(0)
		}
		response := map[string]any{"type": "response", "command": command.Type, "id": command.ID, "success": true}
		switch command.Type {
		case "get_state":
			response["data"] = map[string]any{"sessionId": "rpc-steering-session", "isStreaming": busy}
			emit(response)
		case "prompt", "steer":
			if command.Message == "/mem0-search query" {
				emit(map[string]any{"type": "extension_ui_request", "id": "notice-search", "method": "notify", "message": "memory found", "notifyType": "info"})
				response["data"] = map[string]any{"disposition": "handled"}
				emit(response)
				continue
			}
			if command.Message == "include unit tests" {
				// The engine serializes replies behind final platform delivery.
				// A marker lets the parent release that delivery only once this
				// command has arrived, without relying on a sleep or its reply.
				if err := os.WriteFile("supplement-received", nil, 0o600); err != nil {
					os.Exit(2)
				}
			}
			if command.Type == "steer" && !busy {
				queued = append(queued, command.Message)
				emit(response)
				continue
			}
			if busy && command.Type == "prompt" && command.StreamingBehavior != "steer" {
				response["success"] = false
				response["error"] = "Agent is already processing. Specify streamingBehavior."
				emit(response)
				continue
			}
			emit(response)
			if !busy {
				emit(map[string]any{"type": "agent_start"})
				if command.Message == "hold-for-steering" {
					busy = true
					text("waiting for supplement\n")
					continue
				}
			}
			queued = append(queued, command.Message)
			text("processed: " + strings.Join(queued, " | "))
			queued = nil
			busy = false
			emit(map[string]any{"type": "agent_end"})
		default:
			os.Exit(2)
		}
	}
}

func newRPCSteeringAgent(t *testing.T) *Agent {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return &Agent{
		cmd: executable, cliExtraArgs: []string{"-test.run=^TestPiRPCSteeringHelperProcess$", "--"},
		configEnv: []string{"CC_CONNECT_PI_STEERING_HELPER=1"},
		workDir:   t.TempDir(), model: "fake-model", mode: "default", rpc: true,
	}
}

func newRPCSteeringSession(t *testing.T) core.AgentSession {
	t.Helper()
	session, err := newRPCSteeringAgent(t).StartSession(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	return session
}

func awaitRPCSteeringEvent(t *testing.T, session core.AgentSession, want core.EventType) string {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	var output strings.Builder
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatalf("session closed before %v; output: %q", want, output.String())
			}
			if event.Type == core.EventError {
				t.Fatalf("agent error: %v", event.Error)
			}
			if event.Type == core.EventText {
				output.WriteString(event.Content)
			}
			if event.Type == want {
				return output.String()
			}
		case <-timer.C:
			t.Fatalf("no %v from RPC peer; output: %q", want, output.String())
		}
	}
}

func TestPiRPCSend_StartsIdlePrompt(t *testing.T) {
	session := newRPCSteeringSession(t)
	if err := session.Send("first task", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := awaitRPCSteeringEvent(t, session, core.EventResult); got != "processed: first task" {
		t.Fatalf("reply = %q", got)
	}
}

func TestPiRPCSend_ExtensionCommandDoesNotBlockNextMessage(t *testing.T) {
	session := newRPCSteeringSession(t)
	if err := session.Send("/mem0-search query", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := awaitRPCSteeringEvent(t, session, core.EventResult); got != "memory found" {
		t.Fatalf("extension result = %q", got)
	}
	if err := session.Send("next task", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := awaitRPCSteeringEvent(t, session, core.EventResult); got != "processed: next task" {
		t.Fatalf("next reply = %q", got)
	}
}

func TestPiRPCSend_SteersWhileStreaming(t *testing.T) {
	session := newRPCSteeringSession(t)
	if err := session.Send("hold-for-steering", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := awaitRPCSteeringEvent(t, session, core.EventText); !strings.Contains(got, "waiting for supplement") {
		t.Fatalf("initial response = %q", got)
	}
	if err := session.Send("include unit tests", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := awaitRPCSteeringEvent(t, session, core.EventResult); got != "processed: include unit tests" {
		t.Fatalf("supplement response = %q", got)
	}
}

// Block the first final delivery after Pi has emitted agent_end. The engine
// still considers this turn busy, so /ps must also handle Pi already being idle.
