// Package a2a adapts the native A2A protocol without owning network discovery,
// authentication or authorization. Supply a client whose endpoint and tenant
// are already authorized by the host. Remote tasks are never automatically
// replayed after an uncertain outcome.
package a2a

import (
	"context"
	"errors"
	"iter"

	wire "github.com/a2aproject/a2a-go/v2/a2a"
)

type State string

const (
	Unknown       State = "unknown"
	Pending       State = "pending"
	InputRequired State = "input_required"
	AuthRequired  State = "auth_required"
	Completed     State = "completed"
	Failed        State = "failed"
	Canceled      State = "canceled"
	Rejected      State = "rejected"
)

func ClassifyState(state wire.TaskState) State {
	switch state {
	case wire.TaskStateSubmitted, wire.TaskStateWorking:
		return Pending
	case wire.TaskStateInputRequired:
		return InputRequired
	case wire.TaskStateAuthRequired:
		return AuthRequired
	case wire.TaskStateCompleted:
		return Completed
	case wire.TaskStateFailed:
		return Failed
	case wire.TaskStateCanceled:
		return Canceled
	case wire.TaskStateRejected:
		return Rejected
	default:
		return Unknown
	}
}
func (s State) Terminal() bool {
	return s == Completed || s == Failed || s == Canceled || s == Rejected
}
func (s State) Suspended() bool { return s == InputRequired || s == AuthRequired }

var ErrIncomplete = errors.New("a2a stream ended without a terminal or suspended task state")
var ErrIdentity = errors.New("a2a task or context identity mismatch")

// Protocol is implemented by the official a2aclient.Client.
// The caller owns its HTTP authentication, endpoint validation and tenant.
type Protocol interface {
	SendMessage(context.Context, *wire.SendMessageRequest) (wire.SendMessageResult, error)
	SendStreamingMessage(context.Context, *wire.SendMessageRequest) iter.Seq2[wire.Event, error]
	SubscribeToTask(context.Context, *wire.SubscribeToTaskRequest) iter.Seq2[wire.Event, error]
	GetTask(context.Context, *wire.GetTaskRequest) (*wire.Task, error)
	CancelTask(context.Context, *wire.CancelTaskRequest) (*wire.Task, error)
}
type Client struct{ Protocol Protocol }

type Outcome struct {
	State     State
	TaskID    wire.TaskID
	ContextID string
	Native    wire.Event
}

// Stopped is true only for an explicitly observed terminal task or direct
// response; it does not attest to the remote process tree or side effects.
func (o Outcome) Stopped() bool { return o.State.Terminal() }
func (o Outcome) Success() bool { return o.State == Completed }

func observe(o Outcome, event wire.Event) (Outcome, error) {
	if event == nil {
		return o, errors.New("empty a2a event")
	}
	var info wire.TaskInfo
	switch v := event.(type) {
	case *wire.Task:
		if v == nil {
			return o, errors.New("nil a2a task")
		}
		info = v.TaskInfo()
		if info.TaskID == "" || info.ContextID == "" {
			return o, ErrIdentity
		}
		o.State = ClassifyState(v.Status.State)
	case *wire.TaskStatusUpdateEvent:
		if v == nil {
			return o, errors.New("nil a2a status event")
		}
		info = v.TaskInfo()
		if info.TaskID == "" || info.ContextID == "" {
			return o, ErrIdentity
		}
		o.State = ClassifyState(v.Status.State)
	case *wire.TaskArtifactUpdateEvent:
		if v == nil {
			return o, errors.New("nil a2a artifact event")
		}
		info = v.TaskInfo()
		if info.TaskID == "" || info.ContextID == "" {
			return o, ErrIdentity
		}
	case *wire.Message:
		if v == nil || v.Role != wire.MessageRoleAgent {
			return o, errors.New("a2a returned invalid agent message")
		}
		info = v.TaskInfo()
		if info.TaskID == "" && o.TaskID == "" {
			o.State = Completed
		}
		// A message inside a task is not a task terminal state.
	default:
		return o, errors.New("unknown a2a event")
	}
	if (o.TaskID != "" && info.TaskID != o.TaskID) || (o.ContextID != "" && info.ContextID != o.ContextID) {
		return Outcome{State: Unknown, TaskID: o.TaskID, ContextID: o.ContextID}, ErrIdentity
	}
	if info.TaskID != "" {
		o.TaskID = info.TaskID
	}
	if info.ContextID != "" {
		o.ContextID = info.ContextID
	}
	o.Native = event
	return o, nil
}

func (c Client) Send(ctx context.Context, req *wire.SendMessageRequest) (Outcome, error) {
	if c.Protocol == nil || req == nil || req.Message == nil || req.Message.Role != wire.MessageRoleUser || req.Message.ID == "" {
		return Outcome{State: Unknown}, errors.New("valid authorized protocol and user message required")
	}
	out := Outcome{State: Unknown, TaskID: req.Message.TaskID, ContextID: req.Message.ContextID}
	event, err := c.Protocol.SendMessage(ctx, req)
	if err != nil {
		return out, err
	}
	return observe(out, event)
}
func (c Client) Stream(ctx context.Context, req *wire.SendMessageRequest, visit func(wire.Event) error) (Outcome, error) {
	if c.Protocol == nil || req == nil || req.Message == nil || req.Message.Role != wire.MessageRoleUser || req.Message.ID == "" {
		return Outcome{State: Unknown}, errors.New("valid authorized protocol and user message required")
	}
	out := Outcome{State: Unknown, TaskID: req.Message.TaskID, ContextID: req.Message.ContextID}
	return consume(ctx, out, c.Protocol.SendStreamingMessage(ctx, req), visit)
}

// Watch observes an existing task without sending a second user prompt.
// An explicit context ID binds recovered events to the host's authorized task.
func (c Client) Watch(ctx context.Context, tenant string, id wire.TaskID, contextID string, visit func(wire.Event) error) (Outcome, error) {
	out := Outcome{State: Unknown, TaskID: id, ContextID: contextID}
	if c.Protocol == nil || id == "" || contextID == "" {
		return out, ErrIdentity
	}
	return consume(ctx, out, c.Protocol.SubscribeToTask(ctx, &wire.SubscribeToTaskRequest{ID: id, Tenant: tenant}), visit)
}
func consume(ctx context.Context, out Outcome, events iter.Seq2[wire.Event, error], visit func(wire.Event) error) (Outcome, error) {
	if events == nil {
		return out, ErrIncomplete
	}
	for event, err := range events {
		if err != nil {
			return out, err
		}
		if err = ctx.Err(); err != nil {
			return out, err
		}
		out, err = observe(out, event)
		if err != nil {
			return out, err
		}
		if visit != nil {
			if err = visit(event); err != nil {
				return out, err
			}
		}
		if out.State.Terminal() || out.State.Suspended() {
			return out, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	return out, ErrIncomplete
}
func (c Client) Recover(ctx context.Context, tenant string, id wire.TaskID, contextID string) (Outcome, error) {
	out := Outcome{State: Unknown, TaskID: id, ContextID: contextID}
	if c.Protocol == nil || id == "" || contextID == "" {
		return out, ErrIdentity
	}
	t, err := c.Protocol.GetTask(ctx, &wire.GetTaskRequest{ID: id, Tenant: tenant})
	if err != nil {
		return out, err
	}
	return observe(out, t)
}
func (c Client) Cancel(ctx context.Context, tenant string, id wire.TaskID, contextID string) (Outcome, error) {
	out := Outcome{State: Unknown, TaskID: id, ContextID: contextID}
	if c.Protocol == nil || id == "" || contextID == "" {
		return out, ErrIdentity
	}
	t, err := c.Protocol.CancelTask(ctx, &wire.CancelTaskRequest{ID: id, Tenant: tenant})
	if err != nil {
		return out, err
	}
	// A successful RPC can return a still-working task; do not claim stopped.
	return observe(out, t)
}
