package goagent

import (
	"context"
	"reflect"
	"testing"
)

func TestCapabilities(t *testing.T) {
	c := Capabilities{Streaming: CapabilityNative, Approval: CapabilityHostBridged, Goal: CapabilityFallback, Steering: "invalid"}
	if !c.Has(Streaming) || !c.Has(Approval) || c.Has(Goal) || c.Has(Steering) || c.Has(ToolBridge) {
		t.Fatal(c)
	}
	if c.Validate() == nil {
		t.Fatal("invalid mode accepted")
	}
	req := []Capability{Streaming, Approval, Goal, Steering, ToolBridge, Goal}
	if got := c.Missing(req, nil); !reflect.DeepEqual(got, []Capability{Goal, Steering, ToolBridge}) {
		t.Fatal(got)
	}
	if got := c.Missing(req, []Capability{Goal}); !reflect.DeepEqual(got, []Capability{Steering, ToolBridge}) {
		t.Fatal(got)
	}
	copy := c.Clone()
	copy[Streaming] = CapabilityUnsupported
	if !c.Has(Streaming) {
		t.Fatal("clone mutated original")
	}
}
func TestMessagesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range Messages(ctx, make(chan int)) {
		t.Fatal("cancelled stream emitted")
	}
	c := make(chan int, 2)
	c <- 1
	c <- 2
	close(c)
	count := 0
	for v := range Messages(context.Background(), c) {
		count += v
	}
	if count != 3 {
		t.Fatal(count)
	}
}
