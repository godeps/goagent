package interactive

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/godeps/goagent"
)

type Factory func(map[string]any) (Agent, error)

// Registry is application-owned. Registration is explicit and atomic;
// callers never silently overwrite another driver's identity.
type Registry struct {
	mu      sync.RWMutex
	entries map[string]Factory
}

func (r *Registry) Register(name string, factory Factory) error {
	if name == "" || strings.TrimSpace(name) != name || factory == nil {
		return errors.New("valid agent name and factory required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.entries[name]; exists {
		return fmt.Errorf("agent %q already registered", name)
	}
	if r.entries == nil {
		r.entries = make(map[string]Factory)
	}
	r.entries[name] = factory
	return nil
}

func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.entries))
	for n := range r.entries {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (r *Registry) Create(name string, opts map[string]any) (Agent, error) {
	r.mu.RLock()
	f := r.entries[name]
	r.mu.RUnlock()
	if f == nil {
		return nil, fmt.Errorf("unknown agent %q", name)
	}
	agent, err := f(opts)
	if err != nil {
		return nil, err
	}
	if agent == nil {
		return nil, fmt.Errorf("agent %q factory returned nil", name)
	}
	return agent, nil
}

// SessionCapabilities is an optional, profile-specific declaration. Interface
// presence alone is not proof that a particular provider/profile supports it.
type SessionCapabilities interface {
	Capabilities() goagent.Capabilities
}

func RequireCapabilities(session AgentSession, required, acceptedFallbacks []goagent.Capability) error {
	c := goagent.Capabilities(nil)
	if s, ok := session.(SessionCapabilities); ok {
		c = s.Capabilities()
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if missing := c.Missing(required, acceptedFallbacks); len(missing) > 0 {
		return fmt.Errorf("unsupported session capabilities: %v", missing)
	}
	return nil
}
