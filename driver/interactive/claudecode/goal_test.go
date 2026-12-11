package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	core "github.com/godeps/goagent/driver/interactive/support"
)

type goalTestStdin chan []byte

func (stdin goalTestStdin) Write(p []byte) (int, error) {
	stdin <- append([]byte(nil), p...)
	return len(p), nil
}

func (goalTestStdin) Close() error { return nil }

func TestNativeGoalUsesClaudeCommandAdvertisement(t *testing.T) {
	for _, tc := range []struct {
		name, commands string
		supported      bool
	}{
		{name: "advertised", commands: `[{"name":"goal"}]`, supported: true},
		{name: "missing", commands: `[{"name":"compact"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			stdin := make(goalTestStdin, 4)
			session := &claudeSession{stdin: stdin, ctx: ctx}
			session.alive.Store(true)
			done := make(chan error, 1)
			go func() { done <- session.SendNativeGoal("/goal Verify the result", "message", nil, nil) }()
			read := func() map[string]any {
				t.Helper()
				select {
				case data := <-stdin:
					var message map[string]any
					if err := json.Unmarshal(data, &message); err != nil {
						t.Fatal(err)
					}
					return message
				case <-ctx.Done():
					t.Fatal(ctx.Err())
					return nil
				}
			}
			request := read()
			if request["request_id"] != nativeGoalRequestID || request["request"].(map[string]any)["subtype"] != "initialize" {
				t.Fatalf("unexpected capability request: %v", request)
			}
			session.handleReadLoopLine(`{"type":"control_response","response":{"request_id":"` + nativeGoalRequestID +
				`","subtype":"success","response":{"commands":` + tc.commands + `}}}`)
			select {
			case err := <-done:
				if tc.supported && err != nil || !tc.supported && !errors.Is(err, core.ErrNativeGoalUnavailable) {
					t.Fatalf("SendNativeGoal error = %v", err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if tc.supported {
				read() // The session refreshes applied settings before sending.
				message := read()
				if message["type"] != "user" || message["message"].(map[string]any)["content"] != "/goal Verify the result" {
					t.Fatalf("raw native goal was not sent: %v", message)
				}
			} else if len(stdin) != 0 {
				t.Fatal("unavailable command was forwarded")
			}
		})
	}
}
