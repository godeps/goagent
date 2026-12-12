// Package gopi exposes the native GoPI harness and its checkpoint contract.
// The host owns model admission, tool authorization and durable business
// effects. No CLI process, implicit tool registry or credential discovery is used.
package gopi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	native "github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
)

// Alias native contracts rather than serializing the same checkpoint twice.
// The provider's stable checkpoint format is intentionally preserved.
type (
	Config                  = native.Config
	Runner                  = native.Runner
	Request                 = native.Request
	Message                 = native.Message
	ModelConfig             = native.ModelConfig
	Tool                    = native.Tool
	ToolIntent              = native.ToolIntent
	ToolResult              = native.ToolResult
	ModelStep               = native.ModelStep
	Checkpoints             = native.Checkpoints
	SteeringProvider        = native.SteeringProvider
	ParallelToolCheckpoints = native.ParallelToolCheckpoints
	Result                  = native.Result
	Usage                   = native.Usage
	UsageSummary            = native.UsageSummary
	StreamEvent             = native.StreamEvent
	Event                   = native.Event
	ToolCall                = native.ToolCall
	Function                = native.Function

	Store           = durable.Store
	Run             = durable.Run
	RunOptions      = durable.Options
	ToolRef         = durable.ToolRef
	Executor        = durable.Executor
	ToolReconciler  = durable.ToolReconciler
	ModelReconciler = durable.ModelReconciler
)

const (
	Version            = native.Version
	CheckpointProtocol = native.CheckpointProtocol
	OpenAI             = native.OpenAI
	OpenAIResponses    = native.OpenAIResponses
	Anthropic          = native.Anthropic
	Gemini             = native.Gemini
	RoleUser           = native.RoleUser
	RoleAssistant      = native.RoleAssistant
	RoleTool           = native.RoleTool
	RoleSystem         = native.RoleSystem
)

var (
	ErrSuspended = native.ErrSuspended
	ErrUnknown   = durable.ErrUnknown
	ErrChanged   = durable.ErrChanged
)

func New(cfg Config) (*Runner, error) { return native.New(cfg) }
func NewStore(ctx context.Context, db *sql.DB, dialect string) (*Store, error) {
	return durable.New(ctx, db, dialect)
}
func OpenSQLite(ctx context.Context, dsn string) (*Store, *sql.DB, error) {
	return durable.OpenSQLite(ctx, dsn)
}
func FormatSteering(messages []string) string { return native.FormatSteering(messages) }

// TextMessage is normalized host-supplied chat history, not provider state.
type TextMessage struct{ Role, Content string }
type ToolCatalog interface {
	List(context.Context) ([]Tool, error)
}
type ToolAccess interface {
	ToolCatalog
	Call(context.Context, string, json.RawMessage) (string, error)
}

// TextRequest accepts an already prepared host prompt. Host-specific context
// merging, memory and authorization remain outside this helper.
func TextRequest(system, prompt string, history []TextMessage) Request {
	r := Request{System: system}
	for _, m := range history {
		if m.Role == string(RoleUser) || m.Role == string(RoleAssistant) {
			r.History = append(r.History, Message{Role: native.Role(m.Role), Content: m.Content})
		}
	}
	r.History = append(r.History, Message{Role: RoleUser, Content: prompt})
	return r
}

func WithCatalog(ctx context.Context, req Request, cat ToolCatalog) (Request, error) {
	if cat != nil {
		tools, err := cat.List(ctx)
		if err != nil {
			return Request{}, err
		}
		req.Tools = cloneTools(tools)
	}
	return req, nil
}
func cloneTools(tools []Tool) []Tool {
	out := make([]Tool, 0, len(tools))
	for _, t := range tools {
		t.InputSchema = append(json.RawMessage(nil), t.InputSchema...)
		out = append(out, t)
	}
	if len(tools) == 0 {
		return nil
	}
	return out
}

func RunSteps(ctx context.Context, r *Runner, req Request, cat ToolCatalog, cp Checkpoints) (string, error) {
	if r == nil || cp == nil {
		return "", errors.New("runner and checkpoint owner required")
	}
	req, err := WithCatalog(ctx, req, cat)
	if err != nil {
		return "", err
	}
	return r.Run(ctx, req, cp)
}

// AuthorizedTool resolves only an advertised and currently granted tool.
// A malformed argument or missing grant is a definitive denial. Errors from
// grant discovery or an executor are not represented as settled effects.
// The host must still check schema, identity and authorization at dispatch.
func AuthorizedTool(ctx context.Context, advertised []Tool, cat ToolCatalog, intent ToolIntent) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if cat == nil || !json.Valid(intent.Args) || !strings.HasPrefix(strings.TrimSpace(string(intent.Args)), "{") {
		return false, nil
	}
	var prior *Tool
	for i := range advertised {
		if advertised[i].Name == intent.Name {
			prior = &advertised[i]
			break
		}
	}
	if prior == nil {
		return false, nil
	}
	now, err := cat.List(ctx)
	if err != nil {
		return false, err
	}
	for _, tool := range now {
		// A changed schema or description may be a new version of the grant.
		if tool.Name == prior.Name && tool.Description == prior.Description && string(tool.InputSchema) == string(prior.InputSchema) {
			return true, nil
		}
	}
	return false, nil
}

// RunLocal uses GoPI's own transient SQL checkpoint implementation instead of
// a second in-memory step ledger. It is deliberately not restart-recoverable.
// Use RunSteps with a durable checkpoint owner for workflows or tool effects
// whose receipts must survive process failure.
func RunLocal(ctx context.Context, r *Runner, req Request, access ToolAccess) (string, error) {
	if r == nil {
		return "", errors.New("runner required")
	}
	req, err := WithCatalog(ctx, req, access)
	if err != nil {
		return "", err
	}
	store, db, err := OpenSQLite(ctx, ":memory:")
	if err != nil {
		return "", err
	}
	defer db.Close()
	cp, err := store.Open(ctx, "local-turn", RunOptions{Binding: "local-ephemeral", Execute: func(ctx context.Context, _ ToolRef, in ToolIntent) (ToolResult, error) {
		ok, e := AuthorizedTool(ctx, req.Tools, access, in)
		if e != nil {
			return ToolResult{}, e
		}
		if !ok {
			return ToolResult{Failed: true}, nil
		}
		content, e := access.Call(ctx, in.Name, in.Args)
		if e != nil {
			return ToolResult{}, e
		}
		return ToolResult{Content: content}, nil
	}})
	if err != nil {
		return "", err
	}
	return r.Run(ctx, req, cp)
}
