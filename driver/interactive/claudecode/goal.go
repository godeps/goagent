package claudecode

import (
	"strings"
	"time"

	core "github.com/godeps/goagent/driver/interactive/support"
)

const nativeGoalRequestID = "cc-connect-goal-capabilities"

func (a *Agent) SupportsNativeGoalPrompt() bool { return true }

func (cs *claudeSession) SendNativeGoal(command, messageID string, images []core.ImageAttachment, files []core.FileAttachment) error {
	cs.goalMu.Lock()
	startProbe := cs.goalReady == nil
	if startProbe {
		cs.goalReady = make(chan struct{})
	}
	ready := cs.goalReady
	cs.goalMu.Unlock()
	if startProbe {
		if err := cs.writeJSON(map[string]any{
			"type":       "control_request",
			"request_id": nativeGoalRequestID,
			"request":    map[string]any{"subtype": "initialize"},
		}); err != nil {
			cs.recordNativeGoal(false)
			return err
		}
	}
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	select {
	case <-ready:
		cs.goalMu.Lock()
		supported := cs.goalSupported
		cs.goalMu.Unlock()
		if supported {
			return cs.Send(command, messageID, images, files)
		}
	case <-timeout.C:
	case <-cs.ctx.Done():
		return cs.ctx.Err()
	}
	return core.ErrNativeGoalUnavailable
}

func (cs *claudeSession) recordNativeGoal(supported bool) {
	cs.goalMu.Lock()
	defer cs.goalMu.Unlock()
	if cs.goalReady == nil {
		cs.goalReady = make(chan struct{})
	}
	cs.goalSupported = supported
	if !cs.goalKnown {
		cs.goalKnown = true
		close(cs.goalReady)
	}
}

func hasNativeGoal(commands []any) bool {
	for _, command := range commands {
		name, _ := command.(string)
		if item, ok := command.(map[string]any); ok {
			name, _ = item["name"].(string)
		}
		if strings.TrimPrefix(name, "/") == "goal" {
			return true
		}
	}
	return false
}
