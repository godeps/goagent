package acpcommands

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// Goal tracks the ACP command advertisement, which can arrive before the
// session/new or session/load reply identifies the session to the caller.
type Goal struct {
	mu       sync.Mutex
	sessions map[string]bool
	changed  chan struct{}
}

func (g *Goal) Update(params json.RawMessage) bool {
	var event struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			Kind     string `json:"sessionUpdate"`
			Commands []struct {
				Name string `json:"name"`
			} `json:"availableCommands"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &event) != nil || event.Update.Kind != "available_commands_update" || event.SessionID == "" {
		return false
	}
	advertised := false
	for _, command := range event.Update.Commands {
		if strings.TrimPrefix(command.Name, "/") == "goal" {
			advertised = true
			break
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sessions == nil {
		g.sessions = make(map[string]bool)
	}
	g.sessions[event.SessionID] = advertised
	if g.changed != nil {
		close(g.changed)
		g.changed = nil
	}
	return true
}

// Available waits briefly for the first advertisement for this exact session.
func (g *Goal) Available(ctx context.Context, sessionID string) bool {
	if sessionID == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		g.mu.Lock()
		if supported, known := g.sessions[sessionID]; known {
			g.mu.Unlock()
			return supported
		}
		if g.changed == nil {
			g.changed = make(chan struct{})
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}
