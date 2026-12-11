package codex

import native "github.com/godeps/codex-sdk-go"

// ExecTerminalState classifies codex exec --json events. Unlike app-server
// notifications, a valid exec turn.completed can omit the nested Turn field.
// Callers must separately validate transcript sequencing, exit status,
// truncation and any earlier error events.
func ExecTerminalState(event native.ThreadEvent) Terminal {
	switch event.Type {
	case "error", "turn.failed":
		return Failed
	case "turn.aborted", "turn.cancelled", "turn.canceled", "turn.interrupted":
		return Interrupted
	case "turn.completed":
		if event.Turn == nil {
			return Completed
		}
		return TerminalState(event)
	default:
		return NotTerminal
	}
}
