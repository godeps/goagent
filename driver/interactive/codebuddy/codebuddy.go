// Package codebuddy adapts the native CodeBuddy Go SDK to GoAgent sessions.
// Host workspace authorization, CLI configuration and sandboxing remain
// external responsibilities.
package codebuddy

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	native "github.com/godeps/codebuddy-agent-sdk-go"
	"github.com/godeps/codebuddy-agent-sdk-go/protocol"
	"github.com/godeps/goagent"
	sharedacp "github.com/godeps/goagent/driver/interactive/acp"
	"github.com/godeps/goagent/interactive"
)

var errClosed = errors.New("codebuddy session closed")

type peer interface {
	Send(string) error
	SendContent([]map[string]any) error
	Stream() <-chan protocol.Message
	Interrupt() error
	Close() error
}
type openPeer func(context.Context, *native.Options) (peer, error)

type Agent struct {
	binary, cwd, model string
	env                map[string]string
	envOverrides       map[string]string
	tools              *[]string
	open               openPeer
	mu                 sync.Mutex
	stopped            bool
	sessions           map[*session]struct{}
}

// New supports the default permission profile. Tool approval always
// requires an explicit current request. Unknown permission modes are rejected.
func New(opts map[string]any) (interactive.Agent, error) {
	backend, _ := opts["backend"].(string)
	if backend == "native" {
		return NewNative(opts)
	}
	if backend != "" && backend != "acp" {
		return nil, errors.New("unknown CodeBuddy backend")
	}
	for _, key := range []string{"run_as_user", "permission_profile", "sandbox", "allowed_tools", "disallowed_tools", "dangerously_skip_permissions", "tools"} {
		if v, ok := opts[key]; ok && v != nil {
			return nil, fmt.Errorf("CodeBuddy ACP does not implement %s; explicitly select native where supported", key)
		}
	}
	config := maps.Clone(opts)
	if config == nil {
		config = map[string]any{}
	}
	cmd, _ := config["cmd"].(string)
	if cmd == "" {
		cmd = "codebuddy"
	}
	path, err := exec.LookPath(cmd)
	if err != nil {
		return nil, fmt.Errorf("codebuddy executable: %w", err)
	}
	cmd = path
	cwd, _ := config["work_dir"].(string)
	if cwd == "" {
		return nil, errors.New("codebuddy requires work_dir")
	}
	st, err := os.Stat(cwd)
	if err != nil || !st.IsDir() {
		return nil, errors.New("codebuddy work_dir is not a directory")
	}
	mode, _ := config["mode"].(string)
	if mode != "" && mode != "default" {
		return nil, errors.New("codebuddy only supports default permission mode")
	}
	delete(config, "mode")
	if v, exists := config["env"]; exists && v != nil {
		if _, ok := v.(map[string]string); !ok {
			return nil, errors.New("codebuddy env must be a string map")
		}
		config["replace_env"] = true
	}
	if v, exists := config["env_overrides"]; exists && v != nil {
		m, ok := v.(map[string]string)
		if !ok || config["env"] != nil {
			return nil, errors.New("invalid CodeBuddy env_overrides")
		}
		config["env"] = m
		config["replace_env"] = false
	}
	if v, ok := config["args"]; ok && v != nil {
		a, valid := v.([]string)
		if !valid || len(a) != 1 || a[0] != "--acp" {
			return nil, errors.New("CodeBuddy ACP requires its fixed --acp argument")
		}
	}
	config["cmd"] = []string{cmd}
	config["args"] = []string{"--acp"}
	config["agent_name"] = "codebuddy"
	config["display_name"] = "CodeBuddy"
	return sharedacp.New(config)
}

// NewNative explicitly selects the vendor SDK; no automatic fallback.
func NewNative(opts map[string]any) (interactive.Agent, error) {
	cmd, _ := opts["cmd"].(string)
	if cmd == "" {
		cmd = "codebuddy"
	}
	path, err := exec.LookPath(cmd)
	if err != nil {
		return nil, fmt.Errorf("codebuddy executable: %w", err)
	}
	cwd, _ := opts["work_dir"].(string)
	if cwd == "" {
		return nil, errors.New("codebuddy requires work_dir")
	}
	cwd, err = filepath.Abs(cwd)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(cwd)
	if err != nil || !st.IsDir() {
		return nil, errors.New("codebuddy work_dir is not a directory")
	}
	mode, _ := opts["mode"].(string)
	if mode != "" && mode != "default" {
		return nil, errors.New("codebuddy only supports explicit default permission mode")
	}
	model, _ := opts["model"].(string)
	var env map[string]string
	if supplied, ok := opts["env"].(map[string]string); ok {
		env = maps.Clone(supplied)
	} else if raw, ok := opts["env"]; ok && raw != nil {
		return nil, errors.New("codebuddy env must be map[string]string (full replacement)")
	}
	var overrides map[string]string
	if raw, ok := opts["env_overrides"]; ok {
		values, valid := raw.(map[string]string)
		if !valid || env != nil {
			return nil, errors.New("codebuddy env_overrides must be a string map and cannot be combined with env")
		}
		overrides = maps.Clone(values)
	}
	for _, key := range []string{"run_as_user", "permission_profile", "sandbox", "allowed_tools", "disallowed_tools", "dangerously_skip_permissions"} {
		if value, ok := opts[key]; ok && value != nil {
			return nil, fmt.Errorf("codebuddy does not implement option %s", key)
		}
	}
	var tools *[]string
	if raw, ok := opts["tools"]; ok {
		list, ok := raw.([]string)
		if !ok {
			return nil, errors.New("codebuddy tools must be []string")
		}
		copied := append([]string{}, list...)
		tools = &copied
	}
	return &Agent{binary: path, cwd: cwd, model: model, env: env, envOverrides: overrides, tools: tools, open: func(ctx context.Context, o *native.Options) (peer, error) { return native.NewSession(ctx, o) }, sessions: map[*session]struct{}{}}, nil
}

// WorkspaceAgentOptions returns a defensive constructor snapshot. The host
// must reauthorize the target work_dir and keep environment values private.
func (a *Agent) WorkspaceAgentOptions() map[string]any {
	opts := map[string]any{"cmd": a.binary, "mode": "default", "model": a.model, "backend": "native"}
	if a.env != nil {
		opts["env"] = maps.Clone(a.env)
	}
	if a.envOverrides != nil {
		opts["env_overrides"] = maps.Clone(a.envOverrides)
	}
	if a.tools != nil {
		opts["tools"] = append([]string{}, (*a.tools)...)
	}
	return opts
}
func (a *Agent) GetWorkDir() string { return a.cwd }

func (a *Agent) Name() string { return "codebuddy" }
func (a *Agent) ListSessions(context.Context) ([]interactive.AgentSessionInfo, error) {
	return nil, errors.New("codebuddy session listing unsupported")
}
func (a *Agent) StartSession(ctx context.Context, id string) (interactive.AgentSession, error) {
	if id == "__continue__" {
		return nil, errors.New("explicit codebuddy session ID required for resume")
	}
	a.mu.Lock()
	stopped := a.stopped
	a.mu.Unlock()
	if stopped {
		return nil, errClosed
	}
	life, cancel := context.WithCancel(ctx)
	s := &session{ctx: life, cancel: cancel, expected: id, events: make(chan interactive.Event, 128), pending: map[string]chan interactive.PermissionResult{}, done: make(chan struct{})}
	o := native.NewOptions().WithPathToCLI(a.binary).WithCWD(a.cwd).WithModel(a.model).WithPermissionMode(protocol.PermissionDefault).WithResume(id).WithPersistSession(true)
	o.Env = maps.Clone(a.env)
	if a.envOverrides != nil {
		o.Env = map[string]string{}
		for _, entry := range os.Environ() {
			if k, v, ok := strings.Cut(entry, "="); ok {
				o.Env[k] = v
			}
		}
		maps.Copy(o.Env, a.envOverrides)
	}
	o.Tools = a.tools
	disabled := true
	o.DisableBackgroundTasks = &disabled
	o.CanUseTool = s.approval
	p, err := a.open(life, o)
	if err != nil {
		cancel()
		return nil, err
	}
	s.p = p
	s.alive.Store(true)
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		cancel()
		_ = p.Close()
		return nil, errClosed
	}
	a.sessions[s] = struct{}{}
	a.mu.Unlock()
	go func() { s.read(); a.mu.Lock(); delete(a.sessions, s); a.mu.Unlock() }()
	return s, nil
}
func (a *Agent) Stop() error {
	a.mu.Lock()
	a.stopped = true
	ss := make([]*session, 0, len(a.sessions))
	for s := range a.sessions {
		ss = append(ss, s)
	}
	a.mu.Unlock()
	var err error
	for _, s := range ss {
		err = errors.Join(err, s.Close())
	}
	return err
}

type session struct {
	p            peer
	ctx          context.Context
	cancel       context.CancelFunc
	events       chan interactive.Event
	eventMu      sync.RWMutex
	eventsClosed bool
	done         chan struct{}
	alive        atomic.Bool
	mu           sync.Mutex
	busy         bool
	interrupting bool
	expected, id string
	pending      map[string]chan interactive.PermissionResult
	closeErr     error
}

// Capabilities describes this default-permission native SDK profile.
func (s *session) Capabilities() goagent.Capabilities {
	return goagent.Capabilities{
		goagent.Streaming:            goagent.CapabilityNative,
		goagent.PersistentSession:    goagent.CapabilityNative,
		goagent.ProviderThreadResume: goagent.CapabilityNative,
		goagent.Approval:             goagent.CapabilityHostBridged,
		goagent.UsageAccounting:      goagent.CapabilityNative,
	}
}

func (s *session) Events() <-chan interactive.Event { return s.events }
func (s *session) Alive() bool                      { return s.alive.Load() }
func (s *session) CurrentSessionID() string         { s.mu.Lock(); defer s.mu.Unlock(); return s.id }
func (s *session) Send(prompt, messageID string, images []interactive.ImageAttachment, files []interactive.FileAttachment) error {
	if len(files) > 0 {
		return errors.New("codebuddy file attachments unsupported")
	}
	if strings.TrimSpace(prompt) == "" && len(images) == 0 {
		return errors.New("empty codebuddy input")
	}
	// Build content before taking ownership; no file is written by this adapter.
	blocks := []map[string]any{{"type": "text", "text": prompt}}
	for _, im := range images {
		if !strings.HasPrefix(im.MimeType, "image/") || len(im.Data) == 0 {
			return errors.New("invalid image attachment")
		}
		blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": im.MimeType, "data": base64.StdEncoding.EncodeToString(im.Data)}})
	}
	s.mu.Lock()
	if !s.alive.Load() || s.ctx.Err() != nil {
		s.mu.Unlock()
		return errClosed
	}
	if s.busy || s.interrupting {
		s.mu.Unlock()
		return interactive.ErrAgentTurnBusy
	}
	s.busy = true
	s.mu.Unlock()
	var err error
	if len(images) > 0 {
		err = s.p.SendContent(blocks)
	} else {
		err = s.p.Send(prompt)
	}
	if err != nil {
		// A failed write can have uncertain delivery; do not admit another turn.
		s.cancel()
	}
	return err
}
func (s *session) CancelTurn() error {
	s.mu.Lock()
	if !s.busy || s.interrupting {
		s.mu.Unlock()
		return errors.New("no cancellable codebuddy turn")
	}
	s.interrupting = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.interrupting = false; s.mu.Unlock() }()
	// Block a subsequent Send until the native interrupt request completes.
	// Acknowledgement does not settle the current turn.
	return s.p.Interrupt()
}
func (s *session) Close() error {
	s.cancel()
	<-s.done
	return s.closeErr
}
func (s *session) emit(e interactive.Event) bool {
	s.eventMu.RLock()
	defer s.eventMu.RUnlock()
	if s.eventsClosed {
		return false
	}
	select {
	case s.events <- e:
		return true
	case <-s.ctx.Done():
		return false
	}
}
func (s *session) settle(e interactive.Event) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.busy {
		return false
	}
	e.SessionID = s.id
	e.Done = true
	s.busy = false
	for key, ch := range s.pending {
		delete(s.pending, key)
		ch <- interactive.PermissionResult{Behavior: "deny", Message: "turn ended"}
	}
	return s.emit(e)
}
func (s *session) observeID(id string) bool {
	if id == "" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if (s.expected != "" && s.expected != id) || (s.id != "" && s.id != id) {
		return false
	}
	s.id = id
	return true
}
func (s *session) read() {
	defer close(s.done)
	defer func() { s.cancel(); s.closeErr = s.p.Close() }()
	defer func() { s.cancel(); s.eventMu.Lock(); s.eventsClosed = true; close(s.events); s.eventMu.Unlock() }()
	defer s.alive.Store(false)
	for {
		select {
		case <-s.ctx.Done():
			return
		case m, ok := <-s.p.Stream():
			if !ok {
				s.alive.Store(false)
				s.settle(interactive.Event{Type: interactive.EventError, Error: errors.New("codebuddy stream ended before terminal result")})
				return
			}
			var id string
			switch v := m.(type) {
			case *protocol.SystemMessage:
				id = v.SessionID
			case *protocol.AssistantMessage:
				id = v.SessionID
			case *protocol.UserMessage:
				id = v.SessionID
			case *protocol.ResultMessage:
				id = v.SessionID
			}
			if !s.observeID(id) {
				s.alive.Store(false)
				s.settle(interactive.Event{Type: interactive.EventError, Error: errors.New("codebuddy native session identity changed")})
				s.cancel()
				return
			}
			switch v := m.(type) {
			case *protocol.AssistantMessage:
				for _, b := range v.Message.Content {
					e := interactive.Event{SessionID: s.CurrentSessionID()}
					switch b.Type {
					case "text":
						e.Type = interactive.EventText
						e.Content = b.Text
					case "thinking":
						e.Type = interactive.EventThinking
						e.Content = b.Thinking
					case "tool_use":
						e.Type = interactive.EventToolUse
						e.ToolName = b.Name
						_ = json.Unmarshal(b.Input, &e.ToolInputRaw)
					default:
						continue
					}
					if !s.emit(e) {
						return
					}
				}
			case *protocol.UserMessage:
				for _, b := range v.Message.ContentBlocks() {
					if b.Type == "tool_result" {
						ok := !b.IsError
						if !s.emit(interactive.Event{Type: interactive.EventToolResult, ToolResult: string(b.Content), ToolSuccess: &ok, SessionID: s.CurrentSessionID()}) {
							return
						}
					}
				}
			case *protocol.ResultMessage:
				e := interactive.Event{Type: interactive.EventResult, Content: v.Result, Metadata: map[string]any{"cost_usd": v.TotalCostUSD, "duration_ms": v.DurationMs, "num_turns": v.NumTurns}}
				if v.Usage != nil {
					e.InputTokens = intValue(v.Usage.InputTokens)
					e.OutputTokens = intValue(v.Usage.OutputTokens)
					e.CacheReadInputTokens = intValue(v.Usage.CacheReadInputTokens)
					e.CacheCreationInputTokens = intValue(v.Usage.CacheCreationInputTokens)
				}
				if !v.IsSuccess() {
					e.Type = interactive.EventError
					e.Error = errors.New("codebuddy reported unsuccessful result")
				}
				if s.CurrentSessionID() == "" {
					e.Type = interactive.EventError
					e.Error = errors.New("codebuddy returned no native session identity")
				}
				s.settle(e)
			}
		}
	}
}
func intValue(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func (s *session) approval(ctx context.Context, r *protocol.CanUseToolRequest) (protocol.PermissionResult, error) {
	nonce := "req_" + rand.Text()
	ch := make(chan interactive.PermissionResult, 1)
	s.mu.Lock()
	if !s.busy || s.ctx.Err() != nil {
		s.mu.Unlock()
		return protocol.Deny("no active authorized turn"), nil
	}
	s.pending[nonce] = ch
	id := s.id
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.pending, nonce); s.mu.Unlock() }()
	s.eventMu.RLock()
	if s.eventsClosed {
		s.eventMu.RUnlock()
		return protocol.Deny("session closed"), nil
	}
	select {
	case s.events <- interactive.Event{Type: interactive.EventPermissionRequest, RequestID: nonce, ToolName: r.ToolName, ToolInputRaw: r.InputMap(), SessionID: id}:
		s.eventMu.RUnlock()
	case <-ctx.Done():
		s.eventMu.RUnlock()
		return protocol.Deny("approval cancelled"), nil
	case <-s.ctx.Done():
		s.eventMu.RUnlock()
		return protocol.Deny("session closed"), nil
	}
	select {
	case res := <-ch:
		if res.Behavior == "allow" {
			return protocol.Allow(res.UpdatedInput), nil
		}
		return protocol.Deny(res.Message), nil
	case <-ctx.Done():
		return protocol.Deny("approval cancelled"), nil
	case <-s.ctx.Done():
		return protocol.Deny("session closed"), nil
	}
}
func (s *session) RespondPermission(id string, result interactive.PermissionResult) error {
	if result.Behavior != "allow" && result.Behavior != "deny" {
		return errors.New("invalid approval decision")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.pending[id]
	if !ok || !s.busy || s.ctx.Err() != nil {
		return errors.New("approval no longer pending")
	}
	delete(s.pending, id)
	ch <- result
	return nil
}
