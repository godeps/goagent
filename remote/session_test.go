package remote

import (
	"context"
	"github.com/godeps/goagent/interactive"
	"testing"
	"time"
)

type local struct {
	inputs []string
	closed bool
}

func (l *local) CurrentSessionID() string { return "private" }
func (l *local) Alive() bool              { return !l.closed }
func (l *local) Close() error             { l.closed = true; return nil }
func (l *local) Send(t, id string, _ []interactive.ImageAttachment, _ []interactive.FileAttachment) error {
	l.inputs = append(l.inputs, t)
	return nil
}
func (l *local) Events() <-chan interactive.Event                             { panic("must not consume owner events") }
func (l *local) RespondPermission(string, interactive.PermissionResult) error { panic("no approvals") }

type linkFunc func(Exchange) Reply

func (l linkFunc) Exchange(_ context.Context, x Exchange) (Reply, error) { return l(x), nil }
func TestShareIsScopedAndDetaches(t *testing.T) {
	for _, write := range []bool{false, true} {
		session := &local{}
		seen := 0
		ended := false
		link := linkFunc(func(x Exchange) Reply {
			if x.End {
				ended = true
				return Reply{}
			}
			seen++
			if seen == 1 {
				return Reply{Command: &Command{ID: "op", Share: "s", Kind: "send", Text: "go"}}
			}
			if (x.Receipt.State == "sent") != write {
				t.Fatal(x.Receipt)
			}
			return Reply{Detached: true}
		})
		if err := ShareSession(t.Context(), link, Grant{ID: "s", Agent: "a", Workspace: "w", Until: time.Now().Add(time.Minute), Write: write}, session, make(chan interactive.Event)); err != nil {
			t.Fatal(err)
		}
		if (len(session.inputs) == 1) != write || !ended || session.closed {
			t.Fatal("invalid lifetime or control")
		}
	}
}
func TestReplayRejected(t *testing.T) {
	l := &local{}
	err := ShareSession(t.Context(), linkFunc(func(x Exchange) Reply { return Reply{Command: &Command{ID: "op", Share: "s", Kind: "send", Text: "x"}} }), Grant{ID: "s", Agent: "a", Workspace: "w", Write: true, Until: time.Now().Add(time.Minute)}, l, make(chan interactive.Event))
	if err != ErrDenied || len(l.inputs) != 1 {
		t.Fatal(err)
	}
}

type host struct {
	cmd      Command
	detached bool
}

func (*host) Sessions(context.Context) ([]interactive.AgentSessionInfo, error) { return nil, nil }
func (*host) Attach(context.Context, string) (<-chan interactive.Event, error) {
	return make(chan interactive.Event), nil
}
func (h *host) Submit(_ context.Context, _ string, c Command) error { h.cmd = c; return nil }
func (h *host) Detach(string) error                                 { h.detached = true; return nil }
func TestProxyScope(t *testing.T) {
	h := &host{}
	p := &Proxy{Host: h, NameHint: "device"}
	s, e := p.StartSession(t.Context(), "s")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = p.StartSession(t.Context(), "s"); e == nil {
		t.Fatal("duplicate")
	}
	if e = s.Send("a", "m", nil, nil); e != nil || h.cmd.ID != "m" || h.cmd.Share != "s" {
		t.Fatal(e)
	}
	if e = p.Stop(); e != nil || !h.detached || s.Send("lost", "", nil, nil) == nil {
		t.Fatal(e)
	}
}
