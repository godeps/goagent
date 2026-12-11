package codebuddy

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	native "github.com/godeps/codebuddy-agent-sdk-go"
	"github.com/godeps/codebuddy-agent-sdk-go/protocol"
	"github.com/godeps/goagent/interactive"
)

type fixture struct {
	events           chan protocol.Message
	closeOnce        sync.Once
	interrupted      chan struct{}
	interruptRelease chan struct{}
}

func (p *fixture) Send(string) error                  { return nil }
func (p *fixture) SendContent([]map[string]any) error { return nil }
func (p *fixture) Stream() <-chan protocol.Message    { return p.events }
func (p *fixture) Interrupt() error {
	if p.interrupted != nil {
		close(p.interrupted)
		<-p.interruptRelease
	}
	return nil
}
func (p *fixture) Close() error { p.closeOnce.Do(func() { close(p.events) }); return nil }
func fixtureSession(t *testing.T, id string) (*session, *fixture, *native.Options) {
	t.Helper()
	p := &fixture{events: make(chan protocol.Message, 16)}
	var options *native.Options
	a := &Agent{sessions: map[*session]struct{}{}, open: func(_ context.Context, o *native.Options) (peer, error) { options = o; return p, nil }}
	s, err := a.StartSession(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s.(*session), p, options
}
func next(t *testing.T, s *session) interactive.Event {
	t.Helper()
	select {
	case e, ok := <-s.Events():
		if !ok {
			t.Fatal("event stream closed")
		}
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("event deadline")
		return interactive.Event{}
	}
}
func TestResultAndIdentity(t *testing.T) {
	s, p, o := fixtureSession(t, "saved-session")
	if o.Resume != "saved-session" || o.DangerouslySkipPermissions || o.PermissionMode != protocol.PermissionDefault {
		t.Fatal("unexpected native options")
	}
	if err := s.Send("first", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Send("overlap", "", nil, nil); !errors.Is(err, interactive.ErrAgentTurnBusy) {
		t.Fatalf("overlap accepted: %v", err)
	}
	input, output := 7, 3
	p.events <- &protocol.ResultMessage{Subtype: "success", SessionID: "saved-session", Result: "ok", Usage: &protocol.Usage{InputTokens: &input, OutputTokens: &output}}
	e := next(t, s)
	if e.Type != interactive.EventResult || !e.Done || e.SessionID != "saved-session" || e.InputTokens != 7 || e.OutputTokens != 3 {
		t.Fatalf("invalid result: %+v", e)
	}
	if err := s.Send("second", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	p.events <- &protocol.ResultMessage{Subtype: "success", SessionID: "another-session"}
	if e = next(t, s); e.Type != interactive.EventError || !e.Done {
		t.Fatalf("accepted changed ID: %+v", e)
	}
}
func TestMissingTerminalAndNativeFailure(t *testing.T) {
	t.Run("native-error", func(t *testing.T) {
		s, p, _ := fixtureSession(t, "")
		if err := s.Send("first", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		p.events <- &protocol.ResultMessage{Subtype: "error_max_turns", IsError: true, SessionID: "s"}
		if e := next(t, s); e.Type != interactive.EventError || !e.Done {
			t.Fatal(e)
		}
	})
	t.Run("eof", func(t *testing.T) {
		s, p, _ := fixtureSession(t, "")
		if err := s.Send("first", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		p.Close()
		if e := next(t, s); e.Type != interactive.EventError || !e.Done {
			t.Fatal(e)
		}
	})
}
func TestApprovalNonceAndStaleResponse(t *testing.T) {
	s, p, o := fixtureSession(t, "")
	if err := s.Send("first", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	req := &protocol.CanUseToolRequest{ToolName: "Read", ToolUseID: "reused", Input: []byte(`{"path":"fixture"}`)}
	ask := func() chan protocol.PermissionResult {
		ch := make(chan protocol.PermissionResult, 1)
		go func() { r, _ := o.CanUseTool(t.Context(), req); ch <- r }()
		return ch
	}
	r1 := ask()
	e1 := next(t, s)
	if e1.Type != interactive.EventPermissionRequest {
		t.Fatal(e1)
	}
	if err := s.RespondPermission(e1.RequestID, interactive.PermissionResult{Behavior: "allow"}); err != nil {
		t.Fatal(err)
	}
	if (<-r1).Behavior != protocol.PermissionAllow {
		t.Fatal("approval not forwarded")
	}
	r2 := ask()
	e2 := next(t, s)
	if e1.RequestID == e2.RequestID {
		t.Fatal("reused approval nonce")
	}
	if err := s.RespondPermission(e1.RequestID, interactive.PermissionResult{Behavior: "allow"}); err == nil {
		t.Fatal("stale allow accepted")
	}
	p.events <- &protocol.ResultMessage{Subtype: "success", SessionID: "s"}
	if e := next(t, s); e.Type != interactive.EventResult {
		t.Fatal(e)
	}
	if (<-r2).Behavior != protocol.PermissionDeny {
		t.Fatal("unsettled approval carried into next turn")
	}
	if err := s.RespondPermission(e2.RequestID, interactive.PermissionResult{Behavior: "allow"}); err == nil {
		t.Fatal("approval accepted after turn ended")
	}
}
func TestInterruptCannotAffectNextTurn(t *testing.T) {
	s, p, _ := fixtureSession(t, "")
	p.interrupted = make(chan struct{})
	p.interruptRelease = make(chan struct{})
	if err := s.Send("first", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.CancelTurn() }()
	select {
	case <-p.interrupted:
	case <-time.After(3 * time.Second):
		t.Fatal("interrupt not invoked")
	}
	p.events <- &protocol.ResultMessage{Subtype: "success", SessionID: "s"}
	if e := next(t, s); e.Type != interactive.EventResult {
		t.Fatal(e)
	}
	if err := s.Send("next", "", nil, nil); !errors.Is(err, interactive.ErrAgentTurnBusy) {
		t.Fatal("next turn admitted before interrupt acknowledgement")
	}
	close(p.interruptRelease)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := s.Send("next", "", nil, nil); err != nil {
		t.Fatal(err)
	}
}
