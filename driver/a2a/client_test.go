package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"net/http/httptest"
	"testing"

	wire "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

var _ Protocol = (*a2aclient.Client)(nil)

type fixture struct {
	Protocol
	events      []wire.Event
	task        *wire.Task
	submissions int
}

func (f *fixture) SendStreamingMessage(context.Context, *wire.SendMessageRequest) iter.Seq2[wire.Event, error] {
	f.submissions++
	return func(yield func(wire.Event, error) bool) {
		for _, e := range f.events {
			if !yield(e, nil) {
				return
			}
		}
	}
}
func (f *fixture) SubscribeToTask(context.Context, *wire.SubscribeToTaskRequest) iter.Seq2[wire.Event, error] {
	return func(yield func(wire.Event, error) bool) {
		for _, e := range f.events {
			if !yield(e, nil) {
				return
			}
		}
	}
}
func (f *fixture) GetTask(context.Context, *wire.GetTaskRequest) (*wire.Task, error) {
	return f.task, nil
}
func (f *fixture) CancelTask(context.Context, *wire.CancelTaskRequest) (*wire.Task, error) {
	return f.task, nil
}
func (f *fixture) SendMessage(context.Context, *wire.SendMessageRequest) (wire.SendMessageResult, error) {
	f.submissions++
	return f.task, nil
}
func task(state wire.TaskState) *wire.Task {
	return &wire.Task{ID: "t", ContextID: "c", Status: wire.TaskStatus{State: state}}
}
func request() *wire.SendMessageRequest {
	return &wire.SendMessageRequest{Message: wire.NewMessage(wire.MessageRoleUser, wire.NewTextPart("test"))}
}
func TestStreamRequiresExplicitTerminal(t *testing.T) {
	f := &fixture{events: []wire.Event{task(wire.TaskStateWorking)}}
	c := Client{f}
	out, err := c.Stream(t.Context(), request(), nil)
	if !errors.Is(err, ErrIncomplete) || out.Success() || out.Stopped() || f.submissions != 1 {
		t.Fatalf("%+v %v", out, err)
	}
	f.events = append(f.events, &wire.TaskStatusUpdateEvent{TaskID: "t", ContextID: "c", Status: wire.TaskStatus{State: wire.TaskStateCompleted}})
	out, err = c.Watch(t.Context(), "", "t", "c", nil)
	if err != nil || !out.Success() || !out.Stopped() || f.submissions != 1 {
		t.Fatalf("%+v %v", out, err)
	}
}
func TestCancelAckAndScope(t *testing.T) {
	f := &fixture{task: task(wire.TaskStateWorking)}
	c := Client{f}
	out, err := c.Cancel(t.Context(), "", "t", "c")
	if err != nil || out.Stopped() {
		t.Fatalf("%+v %v", out, err)
	}
	f.task = task(wire.TaskStateCanceled)
	out, err = c.Cancel(t.Context(), "", "t", "c")
	if err != nil || !out.Stopped() || out.Success() {
		t.Fatalf("%+v %v", out, err)
	}
	out, err = c.Recover(t.Context(), "", "other", "c")
	if !errors.Is(err, ErrIdentity) || out.Stopped() {
		t.Fatalf("%+v %v", out, err)
	}
}
func TestInputRequiredAndIdentity(t *testing.T) {
	f := &fixture{events: []wire.Event{task(wire.TaskStateInputRequired)}}
	c := Client{f}
	out, err := c.Stream(t.Context(), request(), nil)
	if err != nil || !out.State.Suspended() || out.Success() || out.Stopped() {
		t.Fatalf("%+v %v", out, err)
	}
	f.events = []wire.Event{task(wire.TaskStateWorking), &wire.Task{ID: "other", ContextID: "c", Status: wire.TaskStatus{State: wire.TaskStateCompleted}}}
	out, err = c.Stream(t.Context(), request(), nil)
	if !errors.Is(err, ErrIdentity) || out.Success() {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestOfficialClientHTTPRoundTrip(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage
			Method string
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || request.Method != "SendMessage" {
			http.Error(w, "invalid protocol request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{"task": task(wire.TaskStateCompleted)}})
	}))
	defer server.Close()
	native, err := a2aclient.NewFromEndpoints(t.Context(), []*wire.AgentInterface{wire.NewAgentInterface(server.URL, wire.TransportProtocolJSONRPC)}, a2aclient.WithJSONRPCTransport(server.Client()))
	if err != nil {
		t.Fatal(err)
	}
	out, err := (Client{Protocol: native}).Send(t.Context(), request())
	if err != nil || !out.Success() || out.TaskID != "t" || out.ContextID != "c" {
		t.Fatalf("%+v %v", out, err)
	}
}
