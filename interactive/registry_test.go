package interactive

import (
	"context"
	"github.com/godeps/goagent"
	"sync"
	"testing"
)

type fixtureAgent struct{}

func (fixtureAgent) Name() string                                               { return "fixture" }
func (fixtureAgent) StartSession(context.Context, string) (AgentSession, error) { return nil, nil }
func (fixtureAgent) ListSessions(context.Context) ([]AgentSessionInfo, error)   { return nil, nil }
func (fixtureAgent) Stop() error                                                { return nil }
func TestRegistry(t *testing.T) {
	var r Registry
	f := func(map[string]any) (Agent, error) { return fixtureAgent{}, nil }
	if e := r.Register("fixture", f); e != nil {
		t.Fatal(e)
	}
	if r.Register("fixture", f) == nil {
		t.Fatal("duplicate accepted")
	}
	if r.Register("bad", nil) == nil {
		t.Fatal("nil accepted")
	}
	if _, e := r.Create("missing", nil); e == nil {
		t.Fatal("missing accepted")
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Go(func() {
			a, e := r.Create("fixture", nil)
			if e != nil || a.Name() != "fixture" {
				t.Errorf("%v %v", a, e)
			}
		})
	}
	wg.Wait()
	if len(r.Names()) != 1 {
		t.Fatal(r.Names())
	}
	if RequireCapabilities(nil, []goagent.Capability{goagent.Goal}, nil) == nil {
		t.Fatal("undeclared capability accepted")
	}
}
