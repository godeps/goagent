// Package goagent defines provider-neutral contracts for agent integrations.
// It does not own host authorization, scheduling, persistence or model routing.
package goagent

import "fmt"

type Capability string
type CapabilityMode string

const (
	CapabilityNative      CapabilityMode = "native"
	CapabilityHostBridged CapabilityMode = "host_bridged"
	CapabilityFallback    CapabilityMode = "fallback"
	CapabilityUnsupported CapabilityMode = "unsupported"
)

const (
	ProviderThreadResume Capability = "provider_thread_resume"
	ToolBridge           Capability = "tool_bridge"
	HumanInput           Capability = "human_input"
	MaxTurns             Capability = "max_turns"
	BudgetUSD            Capability = "budget_usd"
	UsageAccounting      Capability = "usage_accounting"
	Sandboxing           Capability = "sandboxing"
	Streaming            Capability = "streaming"
	Approval             Capability = "approval"
	ProcessSupervision   Capability = "process_supervision"
	PersistentSession    Capability = "persistent_session"
	Steering             Capability = "steering"
	Goal                 Capability = "goal"
	ImageInput           Capability = "image_input"
	FileInput            Capability = "file_input"
)

// Capabilities declares contracts for a specific driver/profile, not an entire vendor.
// Missing or invalid modes never satisfy a requirement.
type Capabilities map[Capability]CapabilityMode

func (c Capabilities) Mode(k Capability) CapabilityMode {
	if m := c[k]; m != "" {
		return m
	}
	return CapabilityUnsupported
}

func (c Capabilities) Has(k Capability) bool {
	m := c.Mode(k)
	return m == CapabilityNative || m == CapabilityHostBridged
}

func (c Capabilities) Clone() Capabilities {
	out := make(Capabilities, len(c))
	for k, v := range c {
		out[k] = v
	}
	return out
}

func (c Capabilities) Validate() error {
	for k, v := range c {
		if k == "" {
			return fmt.Errorf("capability name is required")
		}
		switch v {
		case CapabilityNative, CapabilityHostBridged, CapabilityFallback, CapabilityUnsupported:
		default:
			return fmt.Errorf("capability %q has invalid mode %q", k, v)
		}
	}
	return nil
}

// Missing returns all requirements not provided or explicitly accepted as fallback.
func (c Capabilities) Missing(required, acceptedFallbacks []Capability) []Capability {
	accepted := make(map[Capability]bool, len(acceptedFallbacks))
	for _, k := range acceptedFallbacks {
		if k != "" {
			accepted[k] = true
		}
	}
	missing := make([]Capability, 0, len(required))
	seen := make(map[Capability]bool, len(required))
	for _, k := range required {
		if seen[k] {
			continue
		}
		seen[k] = true
		if k != "" && (c.Has(k) || (c.Mode(k) == CapabilityFallback && accepted[k])) {
			continue
		}
		missing = append(missing, k)
	}
	return missing
}
