package acpcommands

import (
	"context"
	"testing"
)

func TestGoalSnapshotsAreScopedAndReplacePreviousCommands(t *testing.T) {
	var goals Goal
	goals.Update([]byte(`{"sessionId":"other","update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"goal"}]}}`))
	goals.Update([]byte(`{"sessionId":"session","update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"compact"}]}}`))
	if goals.Available(context.Background(), "session") {
		t.Fatal("another session's /goal leaked")
	}
	goals.Update([]byte(`{"sessionId":"session","update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"goal"}]}}`))
	if !goals.Available(context.Background(), "session") {
		t.Fatal("/goal advertisement was missed")
	}
	goals.Update([]byte(`{"sessionId":"session","update":{"sessionUpdate":"available_commands_update","availableCommands":[]}}`))
	if goals.Available(context.Background(), "session") {
		t.Fatal("removed /goal command still available")
	}
}
