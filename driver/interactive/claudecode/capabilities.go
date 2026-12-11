package claudecode

import "github.com/godeps/goagent"

// Capabilities describes the session API, not the installed model/account.
// Do not infer sandbox enforcement or budget support from this declaration.
func (s *claudeSession) Capabilities() goagent.Capabilities {
	return goagent.Capabilities{
		goagent.Streaming:            goagent.CapabilityNative,
		goagent.PersistentSession:    goagent.CapabilityNative,
		goagent.ProviderThreadResume: goagent.CapabilityNative,
		goagent.UsageAccounting:      goagent.CapabilityNative,
	}
}
