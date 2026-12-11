// Package codex shares native app-server session preparation and terminal semantics.
// The caller owns the client, workspace authorization, configuration and cleanup.
package codex

import (
	"context"
	"errors"
	native "github.com/godeps/codex-sdk-go"
	"io"
)

var ErrMissingTerminal = errors.New("codex terminal event missing")

// OpenThread never falls back to a new thread after a resume failure.
func OpenThread(ctx context.Context, client *native.Client, id string, options native.ThreadOptions) (*native.Thread, error) {
	if id != "" {
		return client.ResumeThread(ctx, id, options)
	}
	return client.StartThread(ctx, options)
}

type Terminal string

const (
	NotTerminal Terminal = ""
	Completed   Terminal = "completed"
	Failed      Terminal = "failed"
	Interrupted Terminal = "interrupted"
	Unknown     Terminal = "unknown"
)

// TerminalState classifies native terminal notifications, not EOF or client exit.
func TerminalState(event native.ThreadEvent) Terminal {
	switch event.Type {
	case "turn.failed":
		return Failed
	case "turn.completed":
		if event.Turn == nil {
			return Unknown
		}
		switch event.Turn.Status {
		case native.TurnStatusCompleted:
			return Completed
		case native.TurnStatusFailed:
			return Failed
		case native.TurnStatusInterrupted:
			return Interrupted
		default:
			return Unknown
		}
	default:
		return NotTerminal
	}
}

// Walk consumes native events until EOF or the callback requests a stop.
// It requires an explicit terminal event; the caller decides how to project it.
func Walk(ctx context.Context, stream *native.TurnStream, visit func(native.ThreadEvent) (bool, error)) error {
	var terminal bool
	for {
		e, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			if !terminal {
				return errors.Join(io.ErrUnexpectedEOF, ErrMissingTerminal)
			}
			return nil
		}
		if err != nil {
			return err
		}
		if e == nil {
			continue
		}
		if TerminalState(*e) != NotTerminal {
			terminal = true
		}
		stop, err := visit(*e)
		if err != nil {
			return err
		}
		if stop {
			if !terminal {
				return ErrMissingTerminal
			}
			return nil
		}
	}
}
