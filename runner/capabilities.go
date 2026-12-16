package runner

import "github.com/godeps/goagent"

// Capabilities describes the supervised native turn executor, not the
// interactive cc-connect session implementation or arbitrary installed CLI.
func (e *Executor) Capabilities(agent string) goagent.Capabilities {
	switch agent {
	case "codex":
		if e.CodexPath == "" {
			return nil
		}
	case "claude":
		if e.ClaudePath == "" {
			return nil
		}
	case "codebuddy":
		if e.CodeBuddyPath == "" {
			return nil
		}
	default:
		return nil
	}
	return goagent.Capabilities{
		goagent.Streaming:            goagent.CapabilityNative,
		goagent.ProviderThreadResume: goagent.CapabilityNative,
		goagent.Approval:             goagent.CapabilityHostBridged,
		goagent.ProcessSupervision:   goagent.CapabilityHostBridged,
	}
}
