package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	native "github.com/coder/acp-go-sdk"
	transport "github.com/godeps/goagent/transport/acp"
	"github.com/godeps/goagent/transport/stdio"
)

// ACPConfig is a locally configured executable, never provided by a remote run.
type ACPConfig struct {
	Command string
	Args    []string
}

const acpSessionPrefix = "acp:"

type acpTool struct {
	name  string
	input json.RawMessage
}
type acpHandler struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	sid     native.SessionId
	active  bool
	err     error
	emit    Emitter
	approve Approver
	tools   map[native.ToolCallId]acpTool
}

func (h *acpHandler) fail(err error) error {
	if h.err == nil {
		h.err = err
		h.cancel()
	}
	return err
}
func (h *acpHandler) SessionUpdate(_ context.Context, n native.SessionNotification) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return h.err
	}
	if h.sid != "" && n.SessionId != h.sid {
		return h.fail(errors.New("ACP update belongs to a different session"))
	}
	// Loading history must not emit it as current-turn output.
	if !h.active {
		return nil
	}
	u := n.Update
	if m := u.AgentMessageChunk; m != nil && m.Content.Text != nil {
		if err := emitText(h.emit, m.Content.Text.Text); err != nil {
			return h.fail(err)
		}
	}
	if t := u.ToolCall; t != nil {
		name := string(t.Kind)
		if t.Name != nil && *t.Name != "" {
			name = *t.Name
		}
		if name == "" {
			name = "tool"
		}
		if len(h.tools) >= 4096 {
			return h.fail(errors.New("ACP tool count limit exceeded"))
		}
		h.tools[t.ToolCallId] = acpTool{name, t.RawInput}
		input := t.RawInput
		if len(input) == 0 {
			input = json.RawMessage("{}")
		}
		if err := h.emit(Event{Type: "tool", RequestID: string(t.ToolCallId), Tool: name, Input: input}); err != nil {
			return h.fail(err)
		}
	}
	if t := u.ToolCallUpdate; t != nil {
		old := h.tools[t.ToolCallId]
		if v, ok := t.Name.Value(); ok {
			old.name = v
		}
		if v, ok := t.RawInput.Value(); ok {
			old.input = v
		}
		if len(h.tools) >= 4096 {
			if _, ok := h.tools[t.ToolCallId]; !ok {
				return h.fail(errors.New("ACP tool count limit exceeded"))
			}
		}
		h.tools[t.ToolCallId] = old
		if st, ok := t.Status.Value(); ok && (st == "completed" || st == "failed") {
			raw, err := json.Marshal(t)
			if err != nil {
				return h.fail(err)
			}
			if err = h.emit(Event{Type: "tool_result", RequestID: string(t.ToolCallId), Tool: old.name, Input: raw}); err != nil {
				return h.fail(err)
			}
		}
	}
	return nil
}
func (h *acpHandler) RequestPermission(_ context.Context, r native.RequestPermissionRequest) (native.RequestPermissionResponse, error) {
	deny := native.RequestPermissionResponse{Outcome: native.NewRequestPermissionOutcomeCancelled()}
	h.mu.Lock()
	if h.sid != "" && r.SessionId != h.sid {
		h.fail(errors.New("ACP permission belongs to a different session"))
		h.mu.Unlock()
		return deny, nil
	}
	if !h.active || h.err != nil || h.ctx.Err() != nil {
		h.mu.Unlock()
		return deny, nil
	}
	old := h.tools[r.ToolCall.ToolCallId]
	if v, ok := r.ToolCall.Name.Value(); ok {
		old.name = v
	}
	if old.name == "" {
		if v, ok := r.ToolCall.Kind.Value(); ok {
			old.name = string(v)
		}
	}
	if v, ok := r.ToolCall.RawInput.Value(); ok {
		old.input = v
	}
	h.mu.Unlock()
	var allow, reject native.PermissionOptionId
	for _, o := range r.Options {
		switch o.Kind {
		case native.PermissionOptionKindAllowOnce:
			if allow == "" {
				allow = o.OptionId
			}
		case native.PermissionOptionKindRejectOnce:
			if reject == "" {
				reject = o.OptionId
			}
		}
	}
	// Bind the exact call and available choices, never select persistent grants.
	if reject != "" {
		deny.Outcome = native.NewRequestPermissionOutcomeSelected(reject)
	}
	if allow == "" || old.name == "" || r.ToolCall.ToolCallId == "" || !json.Valid(old.input) {
		return deny, nil
	}
	payload, err := json.Marshal(map[string]any{"tool_use_id": r.ToolCall.ToolCallId, "input": old.input, "request": r.ToolCall, "options": r.Options})
	if err != nil {
		return deny, nil
	}
	ok, err := h.approve(h.ctx, ApprovalRequest{ID: approvalID(string(r.ToolCall.ToolCallId)), Tool: old.name, Input: payload})
	if err != nil || !ok || h.ctx.Err() != nil {
		return deny, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.active || h.err != nil || h.ctx.Err() != nil {
		return deny, nil
	}
	return native.RequestPermissionResponse{Outcome: native.NewRequestPermissionOutcomeSelected(allow)}, nil
}

var errACPHostOperation = errors.New("ACP client filesystem, terminal and elicitation operations are not authorized")

func (*acpHandler) CompleteElicitation(context.Context, native.CompleteElicitationNotification) error {
	return errACPHostOperation
}
func (*acpHandler) CreateElicitation(context.Context, native.CreateElicitationRequest) (native.CreateElicitationResponse, error) {
	return native.CreateElicitationResponse{}, errACPHostOperation
}
func (*acpHandler) ReadTextFile(context.Context, native.ReadTextFileRequest) (native.ReadTextFileResponse, error) {
	return native.ReadTextFileResponse{}, errACPHostOperation
}
func (*acpHandler) WriteTextFile(context.Context, native.WriteTextFileRequest) (native.WriteTextFileResponse, error) {
	return native.WriteTextFileResponse{}, errACPHostOperation
}
func (*acpHandler) CreateTerminal(context.Context, native.CreateTerminalRequest) (native.CreateTerminalResponse, error) {
	return native.CreateTerminalResponse{}, errACPHostOperation
}
func (*acpHandler) KillTerminal(context.Context, native.KillTerminalRequest) (native.KillTerminalResponse, error) {
	return native.KillTerminalResponse{}, errACPHostOperation
}
func (*acpHandler) TerminalOutput(context.Context, native.TerminalOutputRequest) (native.TerminalOutputResponse, error) {
	return native.TerminalOutputResponse{}, errACPHostOperation
}
func (*acpHandler) ReleaseTerminal(context.Context, native.ReleaseTerminalRequest) (native.ReleaseTerminalResponse, error) {
	return native.ReleaseTerminalResponse{}, errACPHostOperation
}
func (*acpHandler) WaitForTerminalExit(context.Context, native.WaitForTerminalExitRequest) (native.WaitForTerminalExitResponse, error) {
	return native.WaitForTerminalExitResponse{}, errACPHostOperation
}

func (e *Executor) runACP(ctx context.Context, req Request, cfg ACPConfig, emit Emitter, approve Approver) (result Result, retErr error) {
	result.State = Failed
	legacy := req.Agent == "codebuddy" && req.AllowLegacyCodeBuddySession && req.SessionID != "" && !strings.HasPrefix(req.SessionID, acpSessionPrefix)
	if req.SessionID != "" && !legacy && (!strings.HasPrefix(req.SessionID, acpSessionPrefix) || len(req.SessionID) == len(acpSessionPrefix)) {
		result.Stopped = true
		return result, errors.New("session belongs to a different backend; select its original backend")
	}
	life, closeLife := context.WithCancel(context.WithoutCancel(ctx))
	defer closeLife()
	turn, cancel := context.WithCancel(ctx)
	defer cancel()
	p := &supervisedProcess{}
	h := &acpHandler{ctx: turn, cancel: cancel, emit: emit, approve: approve, tools: map[native.ToolCallId]acpTool{}, sid: native.SessionId(strings.TrimPrefix(req.SessionID, acpSessionPrefix))}
	var c *transport.Client
	defer func() {
		cancel()
		h.mu.Lock()
		h.active = false
		herr := h.err
		sid := h.sid
		h.mu.Unlock()
		if herr != nil {
			result.State = Unknown
			retErr = errors.Join(retErr, herr)
		}
		if c != nil && ctx.Err() != nil && sid != "" {
			stopCtx, done := context.WithTimeout(context.Background(), 300*time.Millisecond)
			cancelled := make(chan struct{})
			go func() { _ = c.Connection.Cancel(stopCtx, native.CancelNotification{SessionId: sid}); close(cancelled) }()
			select {
			case <-cancelled:
			case <-stopCtx.Done():
			}
			done()
		}
		// Killing/confirming the owned group also releases blocked protocol writes.
		stopErr := p.stop(req.StopProcess)
		if c != nil {
			_ = c.Close()
		}
		closeLife()
		result.Stopped = stopErr == nil
		if stopErr != nil {
			result.State = Unknown
			retErr = errors.Join(retErr, errors.New("ACP process group shutdown not confirmed"), stopErr)
		}
		if ctx.Err() != nil && result.Stopped {
			result.State = Cancelled
			retErr = errors.Join(retErr, ctx.Err())
		}
	}()
	env := make([]string, 0, len(req.Env))
	for k, v := range req.Env {
		env = append(env, k+"="+v)
	}
	var err error
	stopOnInitCancel := context.AfterFunc(turn, closeLife)
	c, err = transport.Dial(life, transport.Options{Process: stdio.Options{Command: cfg.Command, Args: cfg.Args, Dir: req.CWD, Env: env, Stderr: io.Discard, CommandHook: p.hook(req.CommandHook)}, Handler: h})
	stopOnInitCancel()
	if err != nil {
		return result, errors.New("ACP initialization failed")
	}
	// Do not create a replacement conversation after a failed load/resume.
	caps := c.Initialized.AgentCapabilities
	sid := h.sid
	if sid != "" {
		if caps.SessionCapabilities.Resume != nil {
			_, err = c.Connection.ResumeSession(turn, native.ResumeSessionRequest{SessionId: sid, Cwd: req.CWD, McpServers: []native.McpServer{}})
		} else if caps.LoadSession {
			_, err = c.Connection.LoadSession(turn, native.LoadSessionRequest{SessionId: sid, Cwd: req.CWD, McpServers: []native.McpServer{}})
		} else {
			return result, errors.New("ACP agent does not advertise session continuation")
		}
		if err != nil {
			return result, errors.New("ACP session continuation failed; no new session was created")
		}
	} else {
		n, startErr := c.Connection.NewSession(turn, native.NewSessionRequest{Cwd: req.CWD, McpServers: []native.McpServer{}})
		if startErr != nil {
			return result, errors.New("ACP session creation failed")
		}
		sid = n.SessionId
	}
	if strings.TrimSpace(string(sid)) == "" {
		return result, errors.New("ACP session identity missing")
	}
	result.SessionID = acpSessionPrefix + string(sid)
	if legacy {
		// Retain the existing opaque binding: the server and local journal
		// already own this ID. The execution backend is ACP on every turn.
		result.SessionID = req.SessionID
	}
	h.mu.Lock()
	h.sid = sid
	h.active = true
	h.mu.Unlock()
	if err = emit(Event{Type: "started", SessionID: result.SessionID}); err != nil {
		return result, err
	}
	result.State = Unknown
	response, err := c.Connection.Prompt(turn, native.PromptRequest{SessionId: sid, Prompt: []native.ContentBlock{native.TextBlock(req.Prompt)}})
	if err != nil {
		return result, errors.New("ACP prompt terminal outcome unconfirmed")
	}
	switch response.StopReason {
	case native.StopReasonEndTurn:
		result.State = Completed
		return result, nil
	case native.StopReasonCancelled:
		result.State = Cancelled
		return result, errors.New("ACP agent cancelled")
	case native.StopReasonRefusal, native.StopReasonMaxTokens, native.StopReasonMaxTurnRequests:
		result.State = Failed
		return result, errors.New("ACP agent stopped without completing the turn")
	default:
		return result, errors.New("ACP unknown terminal reason")
	}
}
