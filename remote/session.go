// Package remote bridges an explicitly shared GoAgent session. Transports own
// enrollment, authenticated delivery, persistence and project authorization.
package remote

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/godeps/goagent/interactive"
)

var ErrDenied = errors.New("operation outside session grant")
var ErrClosed = errors.New("remote session disconnected")

// A Grant is minted locally for one exposure. A peer never chooses its scope.
// Use a fresh ID after every handoff, even when the native thread is unchanged.
type Grant struct {
	ID, Agent, Workspace string
	Until                time.Time
	Write, Steer, Cancel bool
}

type Command struct {
	ID, Share, Kind, Text string
}
type Receipt struct{ ID, State string }
type Frame struct {
	Sequence   uint64
	Kind, Text string
}
type Exchange struct {
	Grant   Grant
	Frame   *Frame
	Receipt *Receipt
	End     bool
}
type Reply struct {
	Ack      uint64
	Command  *Command
	Detached bool
}

// Link performs an authenticated outbound exchange. A lost response must not
// cause a new command to be created. ShareSession never replays control effects.
type Link interface {
	Exchange(context.Context, Exchange) (Reply, error)
}

// ShareSession mirrors an owner-provided, public event stream, not the agent's
// sole Events channel. Closing the stream, revoking the grant or cancelling ctx
// detaches the observer. None of these operations calls Close on the session.
func ShareSession(ctx context.Context, link Link, g Grant, s interactive.AgentSession, public <-chan interactive.Event) error {
	if s == nil || link == nil || public == nil || g.ID == "" || g.Agent == "" || g.Workspace == "" || !g.Until.After(time.Now()) || g.Until.After(time.Now().Add(24*time.Hour)) {
		return ErrDenied
	}
	ctx, cancel := context.WithDeadline(ctx, g.Until)
	defer cancel()
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		_, _ = link.Exchange(c, Exchange{Grant: g, End: true})
	}()
	seen := make(map[string]bool)
	var seq uint64
	x := Exchange{Grant: g}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.Alive() {
			return ErrClosed
		}
		call, stop := context.WithTimeout(ctx, 5*time.Second)
		reply, err := link.Exchange(call, x)
		stop()
		if err != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
				continue
			}
		}
		if reply.Detached {
			return nil
		}
		if reply.Ack != seq {
			return errors.New("invalid share acknowledgement")
		}
		x = Exchange{Grant: g}
		if c := reply.Command; c != nil {
			if c.Share != g.ID || c.ID == "" || len(c.ID) > 128 || len(seen) >= 4096 || seen[c.ID] {
				return ErrDenied
			}
			seen[c.ID] = true
			if err := ctx.Err(); err != nil {
				return err
			}
			state := "denied"
			if g.Write && s.Alive() {
				switch c.Kind {
				case "send":
					if validInput(c.Text) {
						state = outcome(s.Send(c.Text, c.ID, nil, nil))
					}
				case "steer":
					if op, ok := s.(interactive.UserInputSteerer); ok && g.Steer && validInput(c.Text) {
						sent, e := op.SteerUserInput(c.Text)
						if e != nil {
							state = "unknown"
						} else if sent {
							state = "sent"
						}
					}
				case "cancel":
					if op, ok := s.(interactive.AgentSessionCanceller); ok && g.Cancel {
						state = outcome(op.CancelTurn())
					}
				}
			}
			x.Receipt = &Receipt{ID: c.ID, State: state}
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		case ev, ok := <-public:
			if !ok {
				return nil
			}
			var msg string
			switch ev.Type {
			case interactive.EventText, interactive.EventResult:
				msg = ev.Content
			case interactive.EventToolUse, interactive.EventToolResult:
				msg = ev.ToolName
			case interactive.EventPermissionRequest:
				msg = "approval required locally"
			case interactive.EventUserInputRequest:
				msg = ev.Content
			default:
				continue
			}
			if len(msg) > 16<<10 {
				return errors.New("public frame too large")
			}
			seq++
			x.Frame = &Frame{Sequence: seq, Kind: string(ev.Type), Text: msg}
		}
	}
}
func validInput(s string) bool { return strings.TrimSpace(s) != "" && len(s) <= 8192 }
func outcome(e error) string {
	if e != nil {
		return "unknown"
	}
	return "sent"
}

// Endpoint is implemented by the authorizing host. The proxy never reads
// native session credentials, tool arguments, or machine-wide history.
type Endpoint interface {
	Sessions(context.Context) ([]interactive.AgentSessionInfo, error)
	Attach(context.Context, string) (<-chan interactive.Event, error)
	Submit(context.Context, string, Command) error
	Detach(string) error
}
