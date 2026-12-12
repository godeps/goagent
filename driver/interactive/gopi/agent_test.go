package gopi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/goagent"
	native "github.com/godeps/goagent/driver/gopi"
	"github.com/godeps/goagent/interactive"
)

func reply(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop"}}, "usage": map[string]int{"prompt_tokens": 13, "completion_tokens": 5, "total_tokens": 18}})
}
func toolReply(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call-one","type":"function","function":{"name":%q,"arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, name)
}
func config(url string) native.Config {
	return native.Config{Model: native.ModelConfig{Name: "fixture", BaseURL: url + "/v1", API: native.OpenAI}, Timeout: 10 * time.Second}
}
func newAgent(t *testing.T, o Options) *Agent {
	t.Helper()
	a, err := NewAgent(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err = a.Stop(); err != nil {
			t.Error(err)
		}
	})
	return a
}
func run(t *testing.T, a *Agent, id, msg, prompt string) (interactive.TurnResult, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	return interactive.RunTurn(ctx, a, interactive.TurnRequest{SessionID: id, MessageID: msg, Prompt: prompt, RequiredCapabilities: []goagent.Capability{goagent.PersistentSession}}, nil, nil)
}
func TestPersistentNativeConversationAndDuplicateInput(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		switch calls.Add(1) {
		case 1:
			reply(w, "remembered fixture")
		case 2:
			raw, _ := json.Marshal(body)
			if !strings.Contains(string(raw), "remembered fixture") || !strings.Contains(string(raw), "first prompt") {
				t.Error("native history not restored")
			}
			reply(w, "native resume")
		default:
			t.Error("unexpected repeated model call")
			reply(w, "unexpected")
		}
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "goagent.db")
	store, db, err := native.OpenSQLite(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Config: config(srv.URL), Scope: "tenant-a", Binding: "model-grants-v1", Store: store, Authorize: func(context.Context, string) error { return nil }}
	a := newAgent(t, opts)
	first, err := run(t, a, "", "m1", "first prompt")
	if err != nil || first.State != interactive.TurnCompleted || first.Terminal.Content != "remembered fixture" || first.SessionID == "" || !first.SessionClosed {
		t.Fatalf("first: %+v %v", first, err)
	}
	if err = a.Stop(); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	// Reopen the real GoPI SQLite store in a new Agent.
	store, db, err = native.OpenSQLite(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	opts.Store = store
	b := newAgent(t, opts)
	second, err := run(t, b, first.SessionID, "m2", "second prompt")
	if err != nil || second.State != interactive.TurnCompleted || second.Terminal.Content != "native resume" || second.SessionID != first.SessionID {
		t.Fatalf("second: %+v %v", second, err)
	}
	replay, err := run(t, b, first.SessionID, "m2", "second prompt")
	if err != nil || replay.Terminal.Content != "native resume" || calls.Load() != 2 {
		t.Fatalf("replayed provider: %+v %v calls=%d", replay, err, calls.Load())
	}
	if _, err = run(t, b, first.SessionID, "m2", "changed prompt"); err == nil || calls.Load() != 2 {
		t.Fatal("changed input reused")
	}
	opts.Scope = "tenant-b"
	other := newAgent(t, opts)
	if _, err = other.StartSession(t.Context(), first.SessionID); !errors.Is(err, interactive.ErrSessionIdentity) {
		t.Fatalf("cross-scope resume: %v", err)
	}
	opts.Scope = "tenant-a"
	opts.Binding = "different"
	other2 := newAgent(t, opts)
	if _, err = other2.StartSession(t.Context(), first.SessionID); !errors.Is(err, interactive.ErrSessionIdentity) {
		t.Fatalf("changed binding: %v", err)
	}
}

type catalog struct {
	mu    sync.Mutex
	tools []native.Tool
}

func (c *catalog) List(context.Context) ([]native.Tool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]native.Tool(nil), c.tools...), nil
}
func (c *catalog) revoke() { c.mu.Lock(); defer c.mu.Unlock(); c.tools = nil }
func toolCatalog() *catalog {
	return &catalog{tools: []native.Tool{{Name: "save", Description: "save fixture", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`)}}}
}

func TestApprovalAndDurableSteering(t *testing.T) {
	var calls, tools atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if calls.Add(1) == 1 {
			toolReply(w, "save")
			return
		}
		raw, _ := json.Marshal(body)
		if !strings.Contains(string(raw), "steer fixture") || !strings.Contains(string(raw), "host declined") {
			t.Error("missing durable steering or denial receipt")
		}
		reply(w, "denied without dispatch")
	}))
	defer srv.Close()
	a := newAgent(t, Options{Config: config(srv.URL), Scope: "test", Binding: "fixture", Catalog: toolCatalog(), RequireApproval: true, Execute: func(context.Context, native.ToolRef, native.ToolIntent) (native.ToolResult, error) {
		tools.Add(1)
		return native.ToolResult{}, nil
	}})
	s, err := a.StartSession(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Send("test approval", "approval", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err = s.Send("concurrent", "other", nil, nil); !errors.Is(err, interactive.ErrAgentTurnBusy) {
		t.Fatalf("busy: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	seen := 0
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case e, ok := <-s.Events():
			if !ok {
				t.Fatal("unexpected EOF")
			}
			if e.Type == interactive.EventPermissionRequest {
				seen++
				if accepted, err := s.(interactive.UserInputSteerer).SteerUserInput("steer fixture"); err != nil || !accepted {
					t.Fatalf("steering %v %v", accepted, err)
				}
				if err = s.RespondPermission(e.RequestID, interactive.PermissionResult{Behavior: "allow", UpdatedInput: map[string]any{"changed": true}}); !errors.Is(err, interactive.ErrInvalidApproval) {
					t.Fatal("mutated input accepted")
				}
				if err = s.RespondPermission(e.RequestID, interactive.PermissionResult{Behavior: "deny"}); err != nil {
					t.Fatal(err)
				}
				if err = s.RespondPermission(e.RequestID, interactive.PermissionResult{Behavior: "allow"}); !errors.Is(err, interactive.ErrInvalidApproval) {
					t.Fatal("reused approval accepted")
				}
			}
			if e.Done {
				if e.Type != interactive.EventResult || e.Content != "denied without dispatch" || seen != 1 || tools.Load() != 0 || calls.Load() != 2 {
					t.Fatalf("terminal %+v approvals=%d tools=%d calls=%d", e, seen, tools.Load(), calls.Load())
				}
				return
			}
		}
	}
}
func TestUncertainToolRequiresExplicitRecovery(t *testing.T) {
	var calls, tools, reconciles atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			toolReply(w, "save")
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		if !strings.Contains(string(raw), "existing receipt") {
			t.Error("missing reconciled receipt")
		}
		reply(w, "recovered")
	}))
	defer srv.Close()
	a := newAgent(t, Options{Config: config(srv.URL), Scope: "test", Binding: "fixture", Catalog: toolCatalog(),
		Execute: func(context.Context, native.ToolRef, native.ToolIntent) (native.ToolResult, error) {
			tools.Add(1)
			return native.ToolResult{}, errors.New("response lost")
		},
		ReconcileTool: func(context.Context, native.ToolRef, native.ToolIntent) (native.ToolResult, bool, error) {
			reconciles.Add(1)
			return native.ToolResult{Content: "existing receipt"}, true, nil
		}})
	first, err := run(t, a, "", "same-id", "save once")
	if !errors.Is(err, ErrResumeRequired) || first.State == interactive.TurnCompleted || calls.Load() != 1 || tools.Load() != 1 {
		t.Fatalf("uncertain effect %+v %v", first, err)
	}
	if _, err = run(t, a, first.SessionID, "new-id", "another input"); !errors.Is(err, ErrResumeRequired) {
		t.Fatalf("new turn while blocked: %v", err)
	}
	next, err := run(t, a, first.SessionID, "same-id", "save once")
	if err != nil || next.Terminal.Content != "recovered" || calls.Load() != 2 || tools.Load() != 1 || reconciles.Load() != 1 {
		t.Fatalf("recovery %+v %v models=%d tools=%d reconciles=%d", next, err, calls.Load(), tools.Load(), reconciles.Load())
	}
}
func TestGrantRevocationAndAttachmentRefusal(t *testing.T) {
	var models, tools atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { models.Add(1); toolReply(w, "save") }))
	defer srv.Close()
	cat := toolCatalog()
	a := newAgent(t, Options{Config: config(srv.URL), Scope: "test", Binding: "fixture", Catalog: cat, RequireApproval: true, Execute: func(context.Context, native.ToolRef, native.ToolIntent) (native.ToolResult, error) {
		tools.Add(1)
		return native.ToolResult{}, nil
	}})
	s, err := a.StartSession(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Send("image", "", []interactive.ImageAttachment{{MimeType: "image/png", Data: []byte("fixture")}}, nil); !errors.Is(err, ErrNotSupported) {
		t.Fatal("attachment ignored")
	}
	if err = s.Send("save", "id", nil, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case e, ok := <-s.Events():
			if !ok {
				t.Fatal("unexpected EOF")
			}
			if e.Type == interactive.EventPermissionRequest {
				cat.revoke()
				if err = s.RespondPermission(e.RequestID, interactive.PermissionResult{Behavior: "allow"}); err != nil {
					t.Fatal(err)
				}
			}
			if e.Done {
				if e.Type != interactive.EventError || tools.Load() != 0 || models.Load() != 1 {
					t.Fatalf("revocation failure %+v", e)
				}
				return
			}
		}
	}
}
func TestCancelAndClose(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	a := newAgent(t, Options{Config: config(srv.URL), Scope: "test", Binding: "fixture"})
	s, err := a.StartSession(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Send("cancel", "id", nil, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no model attempt")
	}
	if err = s.(interactive.AgentSessionCanceller).CancelTurn(); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-s.Events():
		if e.Type != interactive.EventError || !errors.Is(e.Error, context.Canceled) {
			t.Fatalf("cancel %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation stalled")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if s.Alive() {
		t.Fatal("closed session alive")
	}
	if _, ok := <-s.Events(); ok {
		t.Fatal("channel not closed")
	}
	if _, err = run(t, a, s.CurrentSessionID(), "id", "cancel"); err == nil || calls.Load() != 1 {
		t.Fatal("ambiguous model call was retried")
	}
}
func TestStreamingProvisionalAndTerminal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"one\",\"object\":\"chat.completion.chunk\",\"model\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"streamed\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"one\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	cfg := config(srv.URL)
	cfg.Stream = true
	a := newAgent(t, Options{Config: cfg, Scope: "test", Binding: "fixture"})
	var text strings.Builder
	r, err := interactive.RunTurn(t.Context(), a, interactive.TurnRequest{Prompt: "stream", RequiredCapabilities: []goagent.Capability{goagent.Streaming}}, func(_ context.Context, e interactive.Event) error {
		if e.Type == interactive.EventText {
			if e.Metadata["provisional"] != true {
				t.Fatal("uncommitted text not marked provisional")
			}
			text.WriteString(e.Content)
		}
		return nil
	}, nil)
	if err != nil || r.State != interactive.TurnCompleted || r.Terminal.Content != "streamed" || text.String() != "streamed" {
		t.Fatalf("stream: %+v %v %q", r, err, text.String())
	}
}
