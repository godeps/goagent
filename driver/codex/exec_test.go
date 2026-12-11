package codex

import (
	native "github.com/godeps/codex-sdk-go"
	"testing"
)

func TestExecTerminalState(t *testing.T) {
	for _, tc := range []struct {
		event string
		want  Terminal
	}{
		{"turn.completed", Completed}, {"turn.failed", Failed}, {"error", Failed}, {"turn.aborted", Interrupted}, {"turn.cancelled", Interrupted}, {"turn.canceled", Interrupted}, {"turn.interrupted", Interrupted}, {"item.completed", NotTerminal},
	} {
		if got := ExecTerminalState(native.ThreadEvent{Type: tc.event}); got != tc.want {
			t.Errorf("%s: %s != %s", tc.event, got, tc.want)
		}
	}
	if TerminalState(native.ThreadEvent{Type: "turn.completed"}) != Unknown {
		t.Fatal("app-server accepted missing nested turn")
	}
}
