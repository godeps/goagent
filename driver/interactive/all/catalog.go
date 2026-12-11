package all

import "sort"

// EvidenceLevel describes release evidence, not live capability availability.
type EvidenceLevel string

const (
	EvidenceLiveResume EvidenceLevel = "live_text_and_resume"
	EvidenceProtocol   EvidenceLevel = "protocol_or_implementation_tests"
)

// DriverInfo names a bundled driver and the evidence level of its integration.
// No value implies that a specific installed CLI, model, credential, or
// security policy works. Use session capability negotiation for those checks.
type DriverInfo struct {
	Name     string
	Evidence EvidenceLevel
}

// Catalog returns a defensive snapshot of the bundled registry. Experimental
// integrations stay selectable, but are not promoted by a fixture pass alone.
func Catalog() []DriverInfo {
	names := NewRegistry().Names()
	out := make([]DriverInfo, 0, len(names))
	for _, name := range names {
		level := EvidenceProtocol
		switch name {
		case "codex", "claudecode", "codebuddy":
			level = EvidenceLiveResume
		}
		out = append(out, DriverInfo{Name: name, Evidence: level})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
