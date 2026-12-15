package remote

import (
	"context"
	"crypto/rand"
	"errors"
	"github.com/godeps/goagent/interactive"
	"sync"
)

// Proxy exposes only sessions explicitly shared by a device. It cannot
// implicitly create a session or enumerate a provider's private threads.
type Proxy struct {
	NameHint string
	Host     Endpoint
	mu       sync.Mutex
	open     map[string]*Session
	stopped  bool
}

func (p *Proxy) Name() string { return p.NameHint }
func (p *Proxy) ListSessions(ctx context.Context) ([]interactive.AgentSessionInfo, error) {
	return p.Host.Sessions(ctx)
}
func (p *Proxy) StartSession(ctx context.Context, id string) (interactive.AgentSession, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id == "" || p.stopped || p.open[id] != nil {
		return nil, ErrDenied
	}
	c, cancel := context.WithCancel(ctx)
	events, e := p.Host.Attach(c, id)
	if e != nil {
		cancel()
		return nil, e
	}
	if p.open == nil {
		p.open = map[string]*Session{}
	}
	s := &Session{p: p, ctx: c, cancel: cancel, id: id, events: events}
	p.open[id] = s
	return s, nil
}
func (p *Proxy) Stop() error {
	p.mu.Lock()
	p.stopped = true
	var ss []*Session
	for _, s := range p.open {
		ss = append(ss, s)
	}
	p.mu.Unlock()
	var err error
	for _, s := range ss {
		err = errors.Join(err, s.Close())
	}
	return err
}

type Session struct {
	p      *Proxy
	ctx    context.Context
	cancel context.CancelFunc
	id     string
	events <-chan interactive.Event
	once   sync.Once
	err    error
}

func (s *Session) Events() <-chan interactive.Event { return s.events }
func (s *Session) CurrentSessionID() string         { return s.id }
func (s *Session) Alive() bool                      { return s.ctx.Err() == nil }
func (s *Session) submit(k, t, id string) error {
	if !s.Alive() {
		return ErrClosed
	}
	if id == "" {
		id = rand.Text()
	}
	if k != "cancel" && !validInput(t) {
		return ErrDenied
	}
	return s.p.Host.Submit(s.ctx, s.id, Command{ID: id, Share: s.id, Kind: k, Text: t})
}
func (s *Session) Send(t, id string, images []interactive.ImageAttachment, files []interactive.FileAttachment) error {
	if len(images)+len(files) != 0 {
		return ErrDenied
	}
	return s.submit("send", t, id)
}
func (s *Session) SteerUserInput(t string) (bool, error) {
	e := s.submit("steer", t, "")
	return e == nil, e
}
func (s *Session) CancelTurn() error                                            { return s.submit("cancel", "", "") }
func (s *Session) RespondPermission(string, interactive.PermissionResult) error { return ErrDenied }
func (s *Session) Close() error {
	s.once.Do(func() {
		s.cancel()
		s.err = s.p.Host.Detach(s.id)
		s.p.mu.Lock()
		delete(s.p.open, s.id)
		s.p.mu.Unlock()
	})
	return s.err
}

var _ interactive.Agent = (*Proxy)(nil)
