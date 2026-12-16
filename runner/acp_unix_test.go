//go:build linux || darwin

package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func acpFixturePeer(mode string) {
	scan := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	write := func(m map[string]any) {
		m["jsonrpc"] = "2.0"
		if enc.Encode(m) != nil {
			os.Exit(9)
		}
	}
	respond := func(id any, result map[string]any) { write(map[string]any{"id": id, "result": result}) }
	notify := func(sid, text string) {
		write(map[string]any{"method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}}}})
	}
	var pending any
	calls := 0
	for scan.Scan() {
		var m map[string]any
		if json.Unmarshal(scan.Bytes(), &m) != nil {
			os.Exit(3)
		}
		params, _ := m["params"].(map[string]any)
		switch m["method"] {
		case "initialize":
			respond(m["id"], map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": mode != "no-resume"}, "authMethods": []any{}})
		case "session/new":
			if mode == "load-error" || mode == "no-resume" {
				os.Exit(7)
			}
			respond(m["id"], map[string]any{"sessionId": "native-fixture"})
		case "session/load":
			if params["sessionId"] != "native-fixture" {
				os.Exit(7)
			}
			if mode == "load-error" {
				write(map[string]any{"id": m["id"], "error": map[string]any{"code": -32603, "message": "unavailable"}})
				continue
			}
			notify("native-fixture", "history should not appear")
			respond(m["id"], map[string]any{})
		case "session/prompt":
			if params["sessionId"] != "native-fixture" {
				os.Exit(8)
			}
			if mode == "eof" {
				os.Exit(0)
			}
			if mode == "mismatch" {
				notify("wrong-fixture", "invalid")
				respond(m["id"], map[string]any{"stopReason": "end_turn"})
				continue
			}
			if mode == "approval" || mode == "persistent" || mode == "approval-twice" {
				pending = m["id"]
				ask := func() {
					calls++
					opts := []any{map[string]any{"kind": "allow_always", "name": "Allow always", "optionId": "always"}, map[string]any{"kind": "reject_once", "name": "Reject", "optionId": "deny"}}
					if mode != "persistent" {
						opts = append(opts, map[string]any{"kind": "allow_once", "name": "Allow once", "optionId": "once"})
					}
					write(map[string]any{"id": fmt.Sprintf("permission-%d", calls), "method": "session/request_permission", "params": map[string]any{"sessionId": "native-fixture", "toolCall": map[string]any{"toolCallId": "tool-fixture", "name": "Write", "rawInput": map[string]any{"file_path": "result.txt", "content": "fixture"}}, "options": opts}})
				}
				ask()
			} else {
				notify("native-fixture", "hello")
				if mode == "cancel" {
					continue
				}
				reason := "end_turn"
				if mode == "refusal" {
					reason = "refusal"
				}
				if mode == "missing" {
					reason = ""
				}
				if mode == "max" {
					reason = "max_tokens"
				}
				respond(m["id"], map[string]any{"stopReason": reason})
			}
		case "session/cancel":
			if mode == "cancel" {
				os.Exit(0)
			}
		default:
			if pending != nil {
				result, _ := m["result"].(map[string]any)
				outcome, _ := result["outcome"].(map[string]any)
				opt, _ := outcome["optionId"].(string)
				if opt == "always" {
					os.Exit(6)
				}
				if mode == "persistent" && opt != "deny" {
					os.Exit(6)
				}
				if mode == "approval" && opt != "once" {
					os.Exit(6)
				}
				if mode == "approval-twice" && calls == 1 {
					if opt != "once" {
						os.Exit(6)
					}
					calls++
					write(map[string]any{"id": "permission-2", "method": "session/request_permission", "params": map[string]any{"sessionId": "native-fixture", "toolCall": map[string]any{"toolCallId": "tool-fixture", "name": "Write", "rawInput": map[string]any{"file_path": "result.txt", "content": "fixture"}}, "options": []any{map[string]any{"kind": "allow_once", "name": "Allow once", "optionId": "once"}, map[string]any{"kind": "reject_once", "name": "Reject", "optionId": "deny"}}}})
					continue
				}
				if mode == "approval-twice" && opt != "deny" {
					os.Exit(6)
				}
				notify("native-fixture", "approved")
				respond(pending, map[string]any{"stopReason": "end_turn"})
				pending = nil
			}
		}
	}
	os.Exit(0)
}
func TestACPDefaultAndStrictRemoteTurn(t *testing.T) {
	for _, tc := range []struct {
		mode, want string
		resume     bool
		approvals  int
	}{
		{"normal", Completed, false, 0}, {"normal", Completed, true, 0}, {"load-error", Failed, true, 0}, {"no-resume", Failed, true, 0}, {"eof", Unknown, false, 0}, {"mismatch", Unknown, false, 0}, {"refusal", Failed, false, 0}, {"max", Failed, false, 0}, {"missing", Unknown, false, 0}, {"approval", Completed, false, 1}, {"persistent", Completed, false, 0}, {"approval-twice", Completed, false, 2}, {"cancel", Cancelled, false, 0},
	} {
		t.Run(fmt.Sprintf("%s-%v", tc.mode, tc.resume), func(t *testing.T) {
			e, req := fixture(t, "codebuddy", tc.mode)
			e.CodeBuddyBackend = ""
			if tc.resume {
				req.SessionID = "acp:native-fixture"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			var text strings.Builder
			ids := []string{}
			r, err := e.Run(ctx, req, func(ev Event) error {
				if ev.Type == "text" {
					text.WriteString(ev.Text)
					if tc.mode == "cancel" {
						cancel()
					}
				}
				return nil
			}, func(_ context.Context, a ApprovalRequest) (bool, error) {
				ids = append(ids, a.ID)
				if a.Tool != "Write" || !strings.Contains(string(a.Input), "result.txt") {
					t.Errorf("wrong scoped approval: %+v", a)
				}
				return len(ids) == 1, nil
			})
			if r.State != tc.want || !r.Stopped || len(ids) != tc.approvals || (err == nil) != (r.State == Completed) {
				t.Fatalf("mode %s: %+v err=%v approvals=%d text=%q", tc.mode, r, err, len(ids), text.String())
			}
			if strings.Contains(text.String(), "history") || strings.Contains(text.String(), "invalid") {
				t.Fatal("foreign or replayed message emitted")
			}
			if len(ids) == 2 && ids[0] == ids[1] {
				t.Fatal("approval nonce reused")
			}
			if tc.want == Completed && r.SessionID != "acp:native-fixture" {
				t.Fatal("session not namespaced")
			}
		})
	}
}
func TestACPLegacySessionAndUnconfirmedStop(t *testing.T) {
	e, req := fixture(t, "codebuddy", "normal")
	e.CodeBuddyBackend = ""
	req.SessionID = "raw-native-session"
	r, err := e.Run(t.Context(), req, func(Event) error { return nil }, func(context.Context, ApprovalRequest) (bool, error) { return false, nil })
	if r.State != Failed || err == nil || !r.Stopped {
		t.Fatalf("legacy session silently switched: %+v %v", r, err)
	}
	req.SessionID = ""
	stop := req.StopProcess
	req.StopProcess = func(c *exec.Cmd) error { _ = stop(c); return fmt.Errorf("unconfirmed") }
	r, err = e.Run(t.Context(), req, func(Event) error { return nil }, func(context.Context, ApprovalRequest) (bool, error) { return false, nil })
	if r.State != Unknown || err == nil || r.Stopped {
		t.Fatalf("unconfirmed stop: %+v %v", r, err)
	}
}

func TestACPAuthorizedLegacyContinuation(t *testing.T) {
	for _, mode := range []string{"normal", "load-error", "no-resume"} {
		t.Run(mode, func(t *testing.T) {
			e, req := fixture(t, "codebuddy", mode)
			e.CodeBuddyBackend = ""
			req.SessionID = "native-fixture"
			req.AllowLegacyCodeBuddySession = true
			var started string
			r, err := e.Run(t.Context(), req, func(ev Event) error {
				if ev.Type == "started" {
					started = ev.SessionID
				}
				if strings.Contains(ev.Text, "history") {
					t.Error("replayed history")
				}
				return nil
			}, func(context.Context, ApprovalRequest) (bool, error) { return false, nil })
			if mode == "normal" {
				if err != nil || r.State != Completed || !r.Stopped || r.SessionID != req.SessionID || started != req.SessionID {
					t.Fatalf("legacy continuation: %+v %v", r, err)
				}
			} else if err == nil || r.State != Failed || !r.Stopped || started != "" {
				t.Fatalf("unexpected fallback: %+v %v", r, err)
			}
		})
	}
}
