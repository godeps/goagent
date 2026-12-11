package interactive

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/godeps/goagent"
)

type turnAgent struct {
	session *turnSession
	opens   int
	resume  string
}

func (a *turnAgent) Name() string { return "fixture" }
func (a *turnAgent) StartSession(_ context.Context, id string) (AgentSession, error) {
	a.opens++
	a.resume = id
	return a.session, nil
}
func (a *turnAgent) ListSessions(context.Context) ([]AgentSessionInfo, error) { return nil, nil }
func (a *turnAgent) Stop() error                                              { return nil }

type turnSession struct {
	id           string
	events       chan Event
	sent, closed int
	decisions    []PermissionResult
	closeErr     error
}

func (s *turnSession) Send(string, string, []ImageAttachment, []FileAttachment) error {
	s.sent++
	return nil
}
func (s *turnSession) RespondPermission(_ string, p PermissionResult) error {
	s.decisions = append(s.decisions, p)
	return nil
}
func (s *turnSession) Events() <-chan Event     { return s.events }
func (s *turnSession) CurrentSessionID() string { return s.id }
func (s *turnSession) Alive() bool              { return s.closed == 0 }
func (s *turnSession) Close() error             { s.closed++; return s.closeErr }
func fixtureTurn(id string, events ...Event) *turnAgent {
	s := &turnSession{id: id, events: make(chan Event, len(events))}
	for _, e := range events {
		s.events <- e
	}
	close(s.events)
	return &turnAgent{session: s}
}
func TestRunTurnExplicitTerminal(t *testing.T) {
	a := fixtureTurn("native", Event{Type: EventPermissionRequest, RequestID: "once"}, Event{Type: EventText, Content: "ok"}, Event{Type: EventResult, Done: true, SessionID: "native", InputTokens: 7})
	r, err := RunTurn(t.Context(), a, TurnRequest{SessionID: "native", Prompt: "probe"}, nil, nil)
	if err != nil || r.State != TurnCompleted || !r.SessionClosed || r.Terminal.InputTokens != 7 || a.opens != 1 || a.session.sent != 1 || a.session.closed != 1 || a.resume != "native" {
		t.Fatalf("%+v %v", r, err)
	}
	if len(a.session.decisions) != 1 || a.session.decisions[0].Behavior != "deny" {
		t.Fatal("implicit approval")
	}
}
func TestRunTurnRejectsUncertainOutcome(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []Event
		want   error
	}{
		{"eof", []Event{{Type: EventText, Content: "partial"}}, ErrIncompleteTurn},
		{"incomplete", []Event{{Type: EventResult}}, ErrIncompleteTurn},
		{"wrong-id", []Event{{Type: EventResult, Done: true, SessionID: "different"}}, ErrSessionIdentity},
		{"autonomous", []Event{{Type: EventResult, Done: true, Autonomous: true}}, ErrUnexpectedAutonomous},
		{"duplicate-approval", []Event{{Type: EventPermissionRequest, RequestID: "r"}, {Type: EventPermissionRequest, RequestID: "r"}}, ErrInvalidApproval},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := fixtureTurn("native", tc.events...)
			r, err := RunTurn(t.Context(), a, TurnRequest{SessionID: "native", Prompt: "probe"}, nil, nil)
			if !errors.Is(err, tc.want) || r.State == TurnCompleted || !r.SessionClosed || a.session.sent != 1 || a.session.closed != 1 {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}
func TestRunTurnRejectsCapabilitiesAndCloseFailure(t *testing.T) {
	a := fixtureTurn("native", Event{Type: EventResult, Done: true})
	r, err := RunTurn(t.Context(), a, TurnRequest{Prompt: "probe", RequiredCapabilities: []goagent.Capability{goagent.Sandboxing}}, nil, nil)
	if err == nil || r.State != TurnFailed || a.session.sent != 0 || !r.SessionClosed {
		t.Fatalf("%+v %v", r, err)
	}
	a = fixtureTurn("native", Event{Type: EventResult, Done: true})
	a.session.closeErr = errors.New("unconfirmed cleanup")
	r, err = RunTurn(t.Context(), a, TurnRequest{Prompt: "probe"}, nil, nil)
	if err == nil || r.State == TurnCompleted || r.SessionClosed {
		t.Fatalf("%+v %v", r, err)
	}
}
func TestRunTurnCancellationAndConcurrentSessions(t *testing.T) {
	a := &turnAgent{session: &turnSession{id: "native", events: make(chan Event)}}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	r, err := RunTurn(ctx, a, TurnRequest{Prompt: "probe"}, nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) || r.State != TurnCanceled || !r.SessionClosed {
		t.Fatalf("%+v %v", r, err)
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			a := fixtureTurn("native", Event{Type: EventResult, Done: true})
			r, e := RunTurn(t.Context(), a, TurnRequest{Prompt: "probe"}, nil, nil)
			if e != nil || r.State != TurnCompleted {
				t.Errorf("%+v %v", r, e)
			}
		})
	}
	wg.Wait()
}
