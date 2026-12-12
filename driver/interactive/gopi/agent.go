// Package gopi integrates the in-process GoPI harness with GoAgent sessions.
// It uses GoPI's conversation, task and receipt stores rather than inventing a
// second persistent session protocol. All model/tools/tenant policy is supplied
// by the embedding application; there are no implicit filesystem/shell tools.
package gopi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godeps/goagent"
	native "github.com/godeps/goagent/driver/gopi"
	"github.com/godeps/goagent/interactive"
	sdk "github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/google/uuid"
)

const version = sdk.CheckpointProtocol + "/goagent-session-v1"

var ErrResumeRequired = errors.New("gopi: unresolved turn; reconcile and explicitly recover its original message ID")
var ErrNotSupported = native.ErrAttachment

// Options are trusted in-process dependencies, not a user-editable JSON map.
// Scope identifies the tenant/workspace; Binding is an immutable non-secret
// model/grant identity selected by the host. A shared Store requires Authorize.
// Its caller must authorize access to historical messages and current grants,
// and serialize cross-process conversation writers. GoPI leases fence effects.
type Options struct {
	Config                 native.Config
	Scope, Binding, System string
	Store                  *native.Store
	Catalog                native.ToolCatalog
	Execute                native.Executor
	ReconcileTool          native.ToolReconciler
	ReconcileModel         native.ModelReconciler
	Authorize              func(context.Context, string) error
	RequireApproval        bool
	// ExtractFile is an optional authorized decoder for non-text files.
	ExtractFile native.FileExtractor
	// MaxGoalRounds enables bounded autonomous goals (1..16). Zero disables.
	MaxGoalRounds int
}

type Agent struct {
	opts     Options
	prefix   string
	store    *native.Store
	db       *sql.DB
	mu       sync.Mutex
	stopped  bool
	sessions map[string]*session
	known    map[string]time.Time
	stopOnce sync.Once
	stopErr  error
}

// New implements the registry factory. A typed Options value is required so
// untrusted maps cannot install executable callbacks or filesystem paths.
func New(opts map[string]any) (interactive.Agent, error) {
	if len(opts) != 1 {
		return nil, errors.New("gopi requires typed options")
	}
	o, ok := opts["options"].(Options)
	if !ok {
		return nil, errors.New("gopi requires typed Options under options")
	}
	return NewAgent(o)
}
func NewAgent(o Options) (*Agent, error) {
	if strings.TrimSpace(o.Scope) == "" || strings.TrimSpace(o.Binding) == "" {
		return nil, errors.New("gopi scope and binding required")
	}
	if o.Store != nil && o.Authorize == nil {
		return nil, errors.New("shared GoPI store requires a host authorizer")
	}
	if o.Catalog != nil && o.Execute == nil {
		return nil, errors.New("tool catalog requires an authorized executor")
	}
	if o.MaxGoalRounds < 0 || o.MaxGoalRounds > 16 {
		return nil, errors.New("invalid goal round limit")
	}
	if o.Config.Timeout < 0 || o.Config.Timeout > 23*time.Hour {
		return nil, errors.New("invalid GoPI timeout")
	}
	if _, err := native.New(o.Config); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(o.Scope))
	a := &Agent{opts: o, prefix: "goagent-gopi:" + hex.EncodeToString(sum[:]) + ":", store: o.Store, sessions: map[string]*session{}, known: map[string]time.Time{}}
	if a.store == nil {
		store, db, err := native.OpenSQLite(context.Background(), ":memory:")
		if err != nil {
			return nil, err
		}
		a.store, a.db = store, db
	}
	return a, nil
}
func (a *Agent) Name() string { return "gopi" }
func (a *Agent) authorize(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !strings.HasPrefix(id, a.prefix) {
		return interactive.ErrSessionIdentity
	}
	if _, err := uuid.Parse(strings.TrimPrefix(id, a.prefix)); err != nil {
		return interactive.ErrSessionIdentity
	}
	if a.opts.Authorize != nil {
		return a.opts.Authorize(ctx, id)
	}
	return nil
}

// Catalog changes invalidate this immutable conversation's grant binding.
func (a *Agent) authorizeCatalog(ctx context.Context, id string, tools []native.Tool) error {
	if err := a.authorize(ctx, id); err != nil {
		return err
	}
	req, err := native.WithCatalog(ctx, native.Request{}, a.opts.Catalog)
	if err != nil {
		return err
	}
	x, err := json.Marshal(req.Tools)
	if err != nil {
		return err
	}
	y, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	if !bytes.Equal(x, y) {
		return errors.New("gopi: authorized tool catalog changed")
	}
	return nil
}

func (a *Agent) StartSession(ctx context.Context, id string) (interactive.AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopped {
		return nil, errors.New("gopi agent stopped")
	}
	fresh := id == ""
	if fresh {
		id = a.prefix + uuid.NewString()
	}
	if err := a.authorize(ctx, id); err != nil {
		return nil, err
	}
	if _, ok := a.sessions[id]; ok {
		return nil, interactive.ErrAgentTurnBusy
	}
	if fresh {
		req, err := native.WithCatalog(ctx, native.Request{System: a.opts.System}, a.opts.Catalog)
		if err != nil {
			return nil, err
		}
		if _, err = a.store.CreateConversation(ctx, durable.ConversationSpec{ID: id, Binding: a.opts.Binding, Version: version, Initial: req}); err != nil {
			return nil, err
		}
	} else {
		c, err := a.store.GetConversation(ctx, id)
		if err != nil {
			return nil, err
		}
		if c.Binding != a.opts.Binding || c.Version != version {
			return nil, interactive.ErrSessionIdentity
		}
		if err = a.authorizeCatalog(ctx, id, c.Context.Tools); err != nil {
			return nil, err
		}
	}
	life, cancel := context.WithCancel(ctx)
	s := &session{agent: a, id: id, life: life, cancel: cancel, events: make(chan interactive.Event, 128)}
	if !fresh {
		_, status, e := s.goalSnapshot(ctx)
		if e != nil {
			cancel()
			return nil, e
		}
		s.goalStatus = status
	}

	a.sessions[id] = s
	a.known[id] = time.Now()
	return s, nil
}
func (a *Agent) ListSessions(ctx context.Context) ([]interactive.AgentSessionInfo, error) {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return nil, errors.New("gopi agent stopped")
	}
	known := make(map[string]time.Time, len(a.known))
	for id, t := range a.known {
		known[id] = t
	}
	a.mu.Unlock()
	out := make([]interactive.AgentSessionInfo, 0, len(known))
	for id, t := range known {
		if err := a.authorize(ctx, id); err != nil {
			continue
		}
		out = append(out, interactive.AgentSessionInfo{ID: id, ModifiedAt: t})
	}
	return out, ctx.Err()
}
func (a *Agent) Stop() error {
	a.stopOnce.Do(func() {
		a.mu.Lock()
		a.stopped = true
		sessions := make([]*session, 0, len(a.sessions))
		for _, s := range a.sessions {
			sessions = append(sessions, s)
		}
		a.mu.Unlock()
		for _, s := range sessions {
			a.stopErr = errors.Join(a.stopErr, s.Close())
		}
		if a.db != nil {
			a.stopErr = errors.Join(a.stopErr, a.db.Close())
		}
	})
	return a.stopErr
}

type session struct {
	agent        *Agent
	id           string
	life         context.Context
	cancel       context.CancelFunc
	events       chan interactive.Event
	mu           sync.Mutex
	wg           sync.WaitGroup
	busy, closed bool
	turnCancel   context.CancelFunc
	run          *native.Run
	pending      *approval
	closeOnce    sync.Once
	goalRunning  atomic.Bool
	goalStatus   string
}
type approval struct {
	id     string
	answer chan interactive.PermissionResult
}

func (s *session) CurrentSessionID() string         { return s.id }
func (s *session) Events() <-chan interactive.Event { return s.events }
func (s *session) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.life.Err() == nil
}
func (s *session) Capabilities() goagent.Capabilities {
	c := goagent.Capabilities{

		goagent.PersistentSession: goagent.CapabilityNative,
		goagent.UsageAccounting:   goagent.CapabilityNative,
		goagent.Steering:          goagent.CapabilityNative,
	}
	// Native resume refers to GoPI's own conversation, not an upstream LLM thread.
	// PersistentSession covers that capability. ProviderThreadResume remains
	// undeclared because no LLM-owned remote thread is required.
	if s.agent.opts.Config.Stream || s.agent.opts.Config.Source != nil ||
		(s.agent.opts.Config.Model.API != "" && s.agent.opts.Config.Model.API != native.OpenAI) {
		c[goagent.Streaming] = goagent.CapabilityNative
	}
	if s.agent.opts.Execute != nil && s.agent.opts.Catalog != nil {
		c[goagent.ToolBridge] = goagent.CapabilityHostBridged
	}
	if s.agent.opts.RequireApproval {
		c[goagent.Approval] = goagent.CapabilityHostBridged
	}
	c[goagent.FileInput] = goagent.CapabilityHostBridged
	if s.agent.opts.Config.Model.ImageEnabled {
		c[goagent.ImageInput] = goagent.CapabilityNative
	}
	if s.agent.opts.MaxGoalRounds > 0 {
		c[goagent.Goal] = goagent.CapabilityHostBridged
	}
	return c
}

func (s *session) Send(prompt, messageID string, images []interactive.ImageAttachment, files []interactive.FileAttachment) error {
	if strings.HasPrefix(messageID, goalPrefix) {
		return errors.New("reserved goal message ID")
	}
	msg, err := native.UserMessage(s.life, prompt, images, files, s.agent.opts.Config.Model.ImageEnabled, s.agent.opts.ExtractFile)
	if err != nil {
		return err
	}
	if messageID == "" {
		messageID = uuid.NewString()
	}
	return s.start(func(ctx context.Context) interactive.Event {
		// A partially completed autonomous goal must be explicitly resumed.
		if _, err := s.pendingGoal(ctx); err != nil {
			return interactive.Event{Type: interactive.EventError, Error: err, Done: true}
		}
		return s.turn(ctx, msg, messageID)
	}, messageID, false)
}

func (s *session) start(f func(context.Context) interactive.Event, id string, goal bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.life.Err() != nil {
		return errors.New("gopi session closed")
	}
	if s.busy {
		return interactive.ErrAgentTurnBusy
	}
	ctx, cancel := context.WithCancel(s.life)
	s.busy, s.turnCancel = true, cancel
	s.goalRunning.Store(goal)
	if goal {
		s.goalStatus = "active"
	}
	s.wg.Add(1)
	go s.execute(ctx, cancel, f, id)
	return nil
}
func (s *session) emit(ctx context.Context, e interactive.Event) bool {
	e.SessionID = s.id
	if s.goalRunning.Load() {
		e.Autonomous = true
	}
	select {
	case s.events <- e:
		return true
	case <-ctx.Done():
		return false
	}
}
func (s *session) execute(ctx context.Context, cancel context.CancelFunc, f func(context.Context) interactive.Event, id string) {
	defer s.wg.Done()
	defer cancel()
	e := f(ctx)
	if e.Metadata == nil {
		e.Metadata = map[string]any{}
	}
	e.Metadata["message_id"] = id
	// Hold the lifecycle lock until the terminal is queued, so a new Send
	// cannot interleave with the previous terminal event. Close cancels life
	// before waiting on this lock, unblocking a stalled consumer.
	s.mu.Lock()
	s.busy = false
	s.turnCancel = nil
	s.run = nil
	s.pending = nil
	s.emit(s.life, e)
	s.goalRunning.Store(false)
	s.mu.Unlock()
}

func (s *session) turn(ctx context.Context, msg native.Message, id string) interactive.Event {
	result, err := s.runTurn(ctx, msg, id)
	if err != nil {
		return interactive.Event{Type: interactive.EventError, Error: err, Done: true}
	}
	if result.Final == nil {
		return interactive.Event{Type: interactive.EventError, Error: interactive.ErrIncompleteTurn, Done: true}
	}
	u := result.Usage
	return interactive.Event{Type: interactive.EventResult, Done: true, Content: result.Final.Content,
		InputTokens: int(u.InputTokens), OutputTokens: int(u.OutputTokens), CacheCreationInputTokens: int(u.CacheWriteTokens), CacheReadInputTokens: int(u.CacheReadTokens),
		Metadata: map[string]any{"usage_reported_steps": u.ReportedSteps, "model_steps": result.ModelSteps, "tool_steps": result.ToolSteps, "usage_includes_replay": true}}
}

func (s *session) runTurn(ctx context.Context, msg native.Message, id string) (native.Result, error) {
	a := s.agent
	var zero native.Result
	if err := a.authorize(ctx, s.id); err != nil {
		return zero, err
	}
	c, err := a.store.GetConversation(ctx, s.id)
	if err != nil {
		return zero, err
	}
	if c.Binding != a.opts.Binding || c.Version != version {
		return zero, interactive.ErrSessionIdentity
	}
	if c.Paused {
		return zero, ErrResumeRequired
	}
	if err = a.authorizeCatalog(ctx, s.id, c.Context.Tools); err != nil {
		return zero, err
	}
	// Reject new submissions while a previous task is unresolved. Existing
	// message IDs can be recovered without issuing a new provider request.
	if c.ActiveTask != "" {
		var match bool
		for after := int64(0); ; {
			turns, e := a.store.ConversationTurns(ctx, s.id, after, 100)
			if e != nil {
				return zero, e
			}
			for _, t := range turns {
				if t.TaskID == c.ActiveTask && t.InputID == id {
					match = true
				}
			}
			if match || len(turns) < 100 {
				break
			}
			after = turns[len(turns)-1].Sequence
		}
		if !match {
			return zero, ErrResumeRequired
		}
	}
	t, err := a.store.EnqueueConversation(ctx, s.id, id, msg)
	if err != nil {
		return zero, err
	}
	task, err := a.store.GetTask(ctx, t.TaskID)
	if err != nil {
		return zero, err
	}
	if task.Binding != a.opts.Binding || task.Version != version {
		return zero, interactive.ErrSessionIdentity
	}
	if task.State == durable.Succeeded {
		if err = json.Unmarshal(task.Result, &zero); err != nil {
			return native.Result{}, err
		}
		return zero, a.authorizeCatalog(ctx, s.id, c.Context.Tools)
	}
	if task.State == durable.Blocked {
		// Only an explicit repeat of the same message ID can reach this branch.
		if err = a.store.ResumeTask(ctx, t.TaskID); err != nil {
			return zero, err
		}
	} else if task.State != durable.Queued && task.State != durable.Running {
		return zero, ErrResumeRequired
	}
	// The lease covers the configured native timeout plus bounded cleanup.
	// An expired owner's effects can only be recovered through reconciler callbacks.
	ttl := a.opts.Config.Timeout
	if ttl <= 0 {
		ttl = 3 * time.Minute
	}
	ttl += time.Minute
	task, lease, err := a.store.ClaimTaskID(ctx, t.TaskID, uuid.NewString(), version, ttl)
	if err != nil {
		return zero, errors.Join(ErrResumeRequired, err)
	}
	var req native.Request
	if err = json.Unmarshal(task.Request, &req); err != nil {
		return zero, err
	}
	finish := func(state durable.TaskState, result json.RawMessage) error {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		return a.store.FinishTask(cleanup, lease, state, result)
	}
	cp, err := a.store.OpenTaskRun(ctx, lease, native.RunOptions{
		Binding: a.opts.Binding,
		Execute: func(ctx context.Context, ref native.ToolRef, in native.ToolIntent) (native.ToolResult, error) {
			if err := a.authorizeCatalog(ctx, s.id, req.Tools); err != nil {
				return native.ToolResult{}, err
			}
			ok, err := native.AuthorizedTool(ctx, req.Tools, a.opts.Catalog, in)
			if err != nil {
				return native.ToolResult{}, err
			}
			if !ok || a.opts.Execute == nil {
				return native.ToolResult{Failed: true}, nil
			}
			if a.opts.RequireApproval {
				allow, e := s.approve(ctx, in)
				if e != nil {
					return native.ToolResult{}, e
				}
				if !allow {
					return native.ToolResult{Failed: true}, nil
				}
				if err = a.authorizeCatalog(ctx, s.id, req.Tools); err != nil {
					return native.ToolResult{}, err
				}
				ok, err = native.AuthorizedTool(ctx, req.Tools, a.opts.Catalog, in)
				if err != nil {
					return native.ToolResult{}, err
				}
				if !ok {
					return native.ToolResult{Failed: true}, nil
				}
			}
			s.emit(ctx, interactive.Event{Type: interactive.EventToolUse, ToolName: in.Name, ToolInputRaw: decodeArgs(in.Args)})
			// The tool effect is not a settled receipt until GoPI commits it.
			return a.opts.Execute(ctx, ref, in)
		},
		ReconcileTool: func(ctx context.Context, ref native.ToolRef, in native.ToolIntent) (native.ToolResult, bool, error) {
			if err := a.authorizeCatalog(ctx, s.id, req.Tools); err != nil {
				return native.ToolResult{}, false, err
			}
			if a.opts.ReconcileTool == nil {
				return native.ToolResult{}, false, nil
			}
			return a.opts.ReconcileTool(ctx, ref, in)
		},
		ReconcileModel: func(ctx context.Context, id string, step int, raw json.RawMessage) (native.ModelStep, bool, error) {
			if err := a.authorizeCatalog(ctx, s.id, req.Tools); err != nil {
				return native.ModelStep{}, false, err
			}
			if a.opts.ReconcileModel == nil {
				return native.ModelStep{}, false, nil
			}
			return a.opts.ReconcileModel(ctx, id, step, raw)
		},
	})
	if err != nil {
		return zero, errors.Join(err, finish(durable.Blocked, nil))
	}
	s.mu.Lock()
	s.run = cp
	s.mu.Unlock()
	cfg := a.opts.Config
	old := cfg.OnDelta
	cfg.OnDelta = func(ev native.StreamEvent) {
		if old != nil {
			old(ev)
		}
		if ev.Delta.Content != "" {
			s.emit(ctx, interactive.Event{Type: interactive.EventText, Content: ev.Delta.Content, Metadata: map[string]any{"provisional": true}})
		}
	}
	previousEvent := cfg.OnEvent
	cfg.OnEvent = func(ev native.Event) {
		if previousEvent != nil {
			previousEvent(ev)
		}
		if ev.Kind == sdk.ToolObserved {
			s.emit(ctx, interactive.Event{Type: interactive.EventToolResult, ToolName: ev.Tool, ToolSuccess: boolPtr(!ev.Failed), Metadata: map[string]any{"step": ev.Step, "index": ev.Index, "receipt_committed": true}})
		}
	}

	r, err := native.New(cfg)
	if err != nil {
		return zero, errors.Join(err, finish(durable.Blocked, nil))
	}
	// The wrapper reauthorizes every step and receipt, including replay.
	res, err := r.RunDetailed(ctx, req, authorizedRun{cp: cp, authorize: func(ctx context.Context) error { return a.authorizeCatalog(ctx, s.id, req.Tools) }})
	if err == nil {
		err = a.authorizeCatalog(ctx, s.id, req.Tools)
	}
	if err != nil {
		// Preserve unknown effects and explicit same-ID recovery. Never create a
		// second task or mark a blocked model/tool call as successful.
		return zero, errors.Join(err, ErrResumeRequired, finish(durable.Blocked, nil))
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return zero, errors.Join(err, finish(durable.Blocked, nil))
	}
	if err = finish(durable.Succeeded, raw); err != nil {
		return zero, errors.Join(ErrResumeRequired, err, finish(durable.Blocked, nil))
	}
	return res, nil
}

type authorizedRun struct {
	cp        *native.Run
	authorize func(context.Context) error
}

func (c authorizedRun) Model(ctx context.Context, i int, raw json.RawMessage, f func(context.Context) (native.ModelStep, error)) (native.ModelStep, error) {
	if err := c.authorize(ctx); err != nil {
		return native.ModelStep{}, err
	}
	return c.cp.Model(ctx, i, raw, func(ctx context.Context) (native.ModelStep, error) {
		if err := c.authorize(ctx); err != nil {
			return native.ModelStep{}, err
		}
		return f(ctx)
	})
}
func (c authorizedRun) Tool(ctx context.Context, i, j int) (native.ToolResult, error) {
	if err := c.authorize(ctx); err != nil {
		return native.ToolResult{}, err
	}
	return c.cp.Tool(ctx, i, j)
}
func (c authorizedRun) Steering(ctx context.Context, i int) ([]string, error) {
	if err := c.authorize(ctx); err != nil {
		return nil, err
	}
	return c.cp.Steering(ctx, i)
}

func boolPtr(b bool) *bool { return &b }
func decodeArgs(raw json.RawMessage) map[string]any {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return m
}
func (s *session) approve(ctx context.Context, in native.ToolIntent) (bool, error) {
	p := &approval{id: uuid.NewString(), answer: make(chan interactive.PermissionResult, 1)}
	s.mu.Lock()
	if s.closed || ctx.Err() != nil {
		s.mu.Unlock()
		return false, context.Canceled
	}
	s.pending = p
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.pending == p {
			s.pending = nil
		}
		s.mu.Unlock()
	}()
	if !s.emit(ctx, interactive.Event{Type: interactive.EventPermissionRequest, RequestID: p.id, ToolName: in.Name, ToolInputRaw: decodeArgs(in.Args)}) {
		return false, ctx.Err()
	}
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case res := <-p.answer:
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return res.Behavior == "allow", nil
	}
}
func (s *session) RespondPermission(id string, res interactive.PermissionResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending
	if p == nil || p.id != id || (res.Behavior != "allow" && res.Behavior != "deny") || len(res.UpdatedInput) != 0 {
		return interactive.ErrInvalidApproval
	}
	s.pending = nil
	p.answer <- res
	return nil
}
func (s *session) SteerUserInput(prompt string) (bool, error) {
	if strings.TrimSpace(prompt) == "" {
		return false, errors.New("steering text required")
	}
	s.mu.Lock()
	r := s.run
	busy := s.busy && !s.closed
	s.mu.Unlock()
	if !busy || r == nil {
		return false, nil
	}
	if err := s.agent.authorize(s.life, s.id); err != nil {
		return false, err
	}
	return true, r.EnqueueSteering(s.life, fmt.Sprintf("%020d-%s", time.Now().UnixNano(), uuid.NewString()), prompt)
}
func (s *session) CancelTurn() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnCancel != nil {
		s.turnCancel()
	}
	return nil
}
func (s *session) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.wg.Wait()
		close(s.events)
		s.agent.mu.Lock()
		delete(s.agent.sessions, s.id)
		s.agent.known[s.id] = time.Now()
		s.agent.mu.Unlock()
	})
	return nil
}

var _ interactive.Agent = (*Agent)(nil)
var _ interactive.AgentSession = (*session)(nil)
var _ interactive.AgentSessionCanceller = (*session)(nil)
var _ interactive.UserInputSteerer = (*session)(nil)
