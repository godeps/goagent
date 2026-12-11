package interactive

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/godeps/goagent"
)

// TurnState is a conservative outcome for an owned, finite native turn.
type TurnState string

const (
	TurnUnknown   TurnState = "unknown"
	TurnCompleted TurnState = "completed"
	TurnFailed    TurnState = "failed"
	TurnCanceled  TurnState = "canceled"
)

var (
	ErrIncompleteTurn       = errors.New("agent stream ended without a successful terminal result")
	ErrSessionIdentity      = errors.New("native session identity changed or missing")
	ErrUnexpectedAutonomous = errors.New("autonomous event in a finite owned turn")
	ErrInvalidApproval      = errors.New("invalid or reused permission request")
)

// TurnRequest is for an explicitly authorized agent/workspace. An empty ID
// opens a new native session; a nonempty ID resumes exactly that session.
// RunTurn never continues an arbitrary latest session or resubmits a prompt.
type TurnRequest struct {
	SessionID            string
	Prompt               string
	MessageID            string
	Images               []ImageAttachment
	Files                []FileAttachment
	RequiredCapabilities []goagent.Capability
	AcceptedFallbacks    []goagent.Capability
}

// TurnResult retains the last observed identity even on uncertain outcomes.
// SessionClosed means Close returned nil, not that an external process tree or
// remote job was independently verified stopped. Terminal usage is unmodified.
type TurnResult struct {
	State         TurnState
	SessionID     string
	Terminal      Event
	SessionClosed bool
}

// TurnObserver consumes native events synchronously, with backpressure.
// An observer/approver must respect context cancellation and must not call
// Send, Close, or read Events on the owned session.
type TurnObserver func(context.Context, Event) error
type TurnApprover func(context.Context, Event) (PermissionResult, error)

// RunTurn owns a single opened native session for one finite request. It closes
// that session on every exit, never retries or infers success from EOF, and
// denies permission requests by default. Agent.Stop and workspace, environment,
// sandbox and remote process ownership remain the caller's responsibility.
// The chosen driver must honor its session context and Close contract.
// Use the native AgentSession API instead for autonomous goals or steering.
func RunTurn(ctx context.Context, agent Agent, req TurnRequest, observe TurnObserver, approve TurnApprover) (out TurnResult, err error) {
	out = TurnResult{State: TurnUnknown, SessionID: req.SessionID}
	if agent == nil || req.SessionID == "__continue__" || (strings.TrimSpace(req.Prompt) == "" && len(req.Images) == 0 && len(req.Files) == 0) {
		out.State = TurnFailed
		return out, errors.New("valid agent, input and explicit resume identity required")
	}
	if err = ctx.Err(); err != nil {
		out.State = TurnCanceled
		return out, err
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	session, e := agent.StartSession(life, req.SessionID)
	if e != nil {
		if ctx.Err() != nil {
			out.State = TurnCanceled
			return out, ctx.Err()
		}
		return out, e
	}
	if session == nil {
		return out, errors.New("agent returned a nil session")
	}
	defer func() {
		// Cancel first to unblock native protocol reads and pending approvals.
		// Do not overwrite the bound ID with a later, unrelated native ID.
		cancel()
		closeErr := session.Close()
		out.SessionClosed = closeErr == nil
		if closeErr != nil {
			if out.State == TurnCompleted {
				out.State = TurnUnknown
			}
			err = errors.Join(err, fmt.Errorf("session close: %w", closeErr))
		}
	}()
	bind := func(id string) error {
		if id == "" {
			return nil
		}
		if out.SessionID != "" && out.SessionID != id {
			return ErrSessionIdentity
		}
		out.SessionID = id
		return nil
	}
	if e = bind(session.CurrentSessionID()); e != nil {
		return out, e
	}
	if e = RequireCapabilities(session, req.RequiredCapabilities, req.AcceptedFallbacks); e != nil {
		out.State = TurnFailed
		return out, e
	}
	if e = session.Send(req.Prompt, req.MessageID, req.Images, req.Files); e != nil {
		if ctx.Err() != nil {
			out.State = TurnCanceled
			return out, ctx.Err()
		}
		return out, e // delivery may be uncertain
	}
	requests := make(map[string]struct{})
	for {
		if e = ctx.Err(); e != nil {
			out.State = TurnCanceled
			return out, e
		}
		select {
		case <-ctx.Done():
			out.State = TurnCanceled
			return out, ctx.Err()
		case event, ok := <-session.Events():
			if !ok {
				return out, ErrIncompleteTurn
			}
			if event.Autonomous {
				return out, ErrUnexpectedAutonomous
			}
			if e = bind(event.SessionID); e != nil {
				return out, e
			}
			if e = bind(session.CurrentSessionID()); e != nil {
				return out, e
			}
			if event.Type == EventPermissionRequest {
				if event.RequestID == "" {
					return out, ErrInvalidApproval
				}
				if _, exists := requests[event.RequestID]; exists {
					return out, ErrInvalidApproval
				}
				requests[event.RequestID] = struct{}{}
				decision := PermissionResult{Behavior: "deny", Message: "no explicit host approval"}
				if approve != nil {
					decision, e = approve(life, event)
					if e != nil {
						return out, e
					}
					if decision.Behavior != "allow" && decision.Behavior != "deny" {
						return out, ErrInvalidApproval
					}
				}
				if e = ctx.Err(); e != nil {
					out.State = TurnCanceled
					return out, e
				}
				if e = session.RespondPermission(event.RequestID, decision); e != nil {
					return out, e
				}
			}
			if observe != nil {
				if e = observe(life, event); e != nil {
					return out, e
				}
			}
			if e = ctx.Err(); e != nil {
				out.State = TurnCanceled
				return out, e
			}
			if event.Type == EventError || event.Error != nil {
				out.Terminal = event
				out.State = TurnFailed
				if event.Error != nil {
					return out, event.Error
				}
				return out, errors.New("agent reported failure")
			}
			if event.Type == EventResult && event.Done {
				out.Terminal = event
				if out.SessionID == "" {
					return out, ErrSessionIdentity
				}
				out.State = TurnCompleted
				return out, nil
			}
		}
	}
}
