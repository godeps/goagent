package runner

import (
	"context"
	"errors"
	"github.com/godeps/codex-sdk-go"
	"strings"
	"time"
)

// Steering is scoped to the current native turn. Hosts authorize, journal
// and deduplicate each instruction before returning it. Report is called
// once for a consumed instruction. Errors are ambiguous and never retried.
type Steering interface {
	Next(ctx context.Context, turnID string) (string, string, error)
	Report(ctx context.Context, turnID, operation string, err error)
}
type steeringKey struct{}

func WithSteering(ctx context.Context, control Steering) context.Context {
	return context.WithValue(ctx, steeringKey{}, control)
}
func serveSteering(ctx context.Context, h *codex.TurnHandle) func() {
	c, ok := ctx.Value(steeringKey{}).(Steering)
	if !ok || h.ID() == "" {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		seen := map[string]bool{}
		tick := time.NewTicker(400 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			id, text, err := c.Next(ctx, h.ID())
			if err != nil || id == "" || ctx.Err() != nil {
				continue
			}
			if seen[id] || len(seen) >= 1024 || len(id) > 128 {
				return
			}
			seen[id] = true
			err = errors.New("invalid steering input")
			if len(text) <= 8192 && strings.TrimSpace(text) != "" {
				req, stop := context.WithTimeout(ctx, 8*time.Second)
				err = h.SteerContext(req, codex.TextInput(text))
				stop()
			}
			req, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			c.Report(req, h.ID(), id, err)
			stop()
		}
	}()
	return func() { cancel(); <-done }
}
