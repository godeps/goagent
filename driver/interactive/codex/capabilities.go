package codex

import "github.com/godeps/goagent"

// Capabilities reports only the explicit app-server profile contracts.
// Named sandbox guarantees, budgets and native goals must be verified against
// the actual runtime by the host; a driver name is not authorization.
func (s *appServerSession) Capabilities() goagent.Capabilities {
	return goagent.Capabilities{
		goagent.Streaming:            goagent.CapabilityNative,
		goagent.PersistentSession:    goagent.CapabilityNative,
		goagent.ProviderThreadResume: goagent.CapabilityNative,
		goagent.Approval:             goagent.CapabilityHostBridged,
		goagent.HumanInput:           goagent.CapabilityHostBridged,
	}
}
