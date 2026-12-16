package runner

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	native "github.com/godeps/codebuddy-agent-sdk-go"
	"github.com/godeps/codebuddy-agent-sdk-go/protocol"
)

// runCodeBuddy uses the native SDK, with the same explicit host process
// supervision, finite turn and request-scoped approval as other drivers.
func (e *Executor) runCodeBuddy(ctx context.Context, req Request, emit Emitter, approve Approver) (result Result, returnErr error) {
	result = Result{State: Unknown, SessionID: req.SessionID}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	p := &supervisedProcess{}
	background := true
	opts := native.NewOptions().WithPathToCLI(e.CodeBuddyPath).WithCWD(req.CWD).WithEnv(req.Env).WithPermissionMode(protocol.PermissionDefault).WithResume(req.SessionID).WithPersistSession(true).WithCommandHook(p.hook(req.CommandHook)).WithStrictControl(true)
	opts.DisableBackgroundTasks = &background
	opts.StrictMcpConfig = true
	opts.IncludePartialMessages = true
	opts.WithCanUseTool(func(c context.Context, r *protocol.CanUseToolRequest) (protocol.PermissionResult, error) {
		if r == nil || r.ToolName == "" || !json.Valid(r.Input) || c.Err() != nil {
			return protocol.Deny("Invalid or expired approval request"), nil
		}
		// Preserve exact native input and ID. A fresh host request ID is issued on every callback.
		payload, err := json.Marshal(map[string]any{"tool_use_id": r.ToolUseID, "input": r.Input})
		if err != nil {
			return protocol.Deny("Invalid approval input"), nil
		}
		allow, err := approve(c, ApprovalRequest{ID: approvalID(r.ToolUseID), Tool: r.ToolName, Input: payload})
		if err != nil || c.Err() != nil {
			return protocol.Deny("Remote approval unavailable"), nil
		}
		if allow {
			return protocol.Allow(nil), nil
		}
		return protocol.Deny("Request declined"), nil
	})
	var session *native.Session
	defer func() {
		var stopErr error
		if ctx.Err() != nil || returnErr != nil {
			cancel()
			stopErr = p.stop(req.StopProcess)
		}
		var closeErr error
		if session != nil {
			closeErr = session.Close()
		}
		cancel()
		stopErr = errors.Join(stopErr, p.stop(req.StopProcess))
		result.Stopped = closeErr == nil && stopErr == nil
		if !result.Stopped {
			result.State = Unknown
			returnErr = errors.Join(returnErr, errors.New("codebuddy process group shutdown was not confirmed"), closeErr, stopErr)
		} else if ctx.Err() != nil {
			result.State = Cancelled
			returnErr = errors.Join(returnErr, ctx.Err())
		}
	}()
	var err error
	session, err = native.NewSession(life, opts)
	if err != nil {
		result.State = Failed
		return result, errors.New("codebuddy CLI initialization failed")
	}
	if err = emit(Event{Type: "started", SessionID: req.SessionID}); err != nil {
		return result, err
	}
	if err = session.Send(req.Prompt); err != nil {
		return result, errors.New("codebuddy query start has uncertain outcome")
	}
	observed := req.SessionID
	observe := func(id string) bool {
		if id == "" {
			return true
		}
		if observed != "" && observed != id {
			return false
		}
		observed = id
		result.SessionID = id
		return true
	}
	partial, emitted := false, false
	sendText := func(s string) error {
		if s == "" {
			return nil
		}
		emitted = true
		return emitText(emit, s)
	}
	for {
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case msg, ok := <-session.Stream():
			if !ok {
				return result, errors.New("codebuddy stream ended without a terminal result")
			}
			var id string
			switch m := msg.(type) {
			case *protocol.SystemMessage:
				id = m.SessionID
			case *protocol.PartialAssistantMessage:
				id = m.SessionID
			case *protocol.AssistantMessage:
				id = m.SessionID
			case *protocol.UserMessage:
				id = m.SessionID
			case *protocol.ResultMessage:
				id = m.SessionID
			}
			if !observe(id) {
				return result, errors.New("codebuddy native session identity changed")
			}
			switch m := msg.(type) {
			case *protocol.PartialAssistantMessage:
				var frame struct {
					Type  string
					Delta struct{ Type, Text string }
				}
				if json.Unmarshal(m.Event, &frame) == nil {
					if frame.Type == "message_start" {
						partial = false
					}
					if frame.Type == "content_block_delta" && frame.Delta.Type == "text_delta" {
						partial = true
						if err = sendText(frame.Delta.Text); err != nil {
							return result, err
						}
					}
				}
			case *protocol.AssistantMessage:
				for _, block := range m.Message.Content {
					switch block.Type {
					case "text":
						if !partial {
							if err = sendText(block.Text); err != nil {
								return result, err
							}
						}
					case "tool_use":
						if block.ID != "" && block.Name != "" && json.Valid(block.Input) {
							if err = emit(Event{Type: "tool", RequestID: block.ID, Tool: block.Name, Input: block.Input}); err != nil {
								return result, err
							}
						}
					}
				}
				partial = false
			case *protocol.UserMessage:
				for _, block := range m.Message.ContentBlocks() {
					if block.Type == "tool_result" && block.ToolUseID != "" {
						payload, marshalErr := json.Marshal(block)
						if marshalErr != nil {
							return result, marshalErr
						}
						if err = emit(Event{Type: "tool_result", RequestID: block.ToolUseID, Input: payload}); err != nil {
							return result, err
						}
					}
				}
			case *protocol.ResultMessage:
				if strings.TrimSpace(m.SessionID) == "" || observed == "" {
					return result, errors.New("codebuddy result missing native session identity")
				}
				if !m.IsSuccess() {
					result.State = Failed
					return result, errors.New("codebuddy reported unsuccessful result")
				}
				if !emitted {
					if err = sendText(m.Result); err != nil {
						return result, err
					}
				}
				result.State = Completed
				return result, nil
			}
		}
	}
}
