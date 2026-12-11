// Package all offers explicit registration of the migrated interactive drivers.
// Import individual driver packages instead when a host only needs one.
package all

import (
	"github.com/godeps/goagent/driver/interactive/acp"
	"github.com/godeps/goagent/driver/interactive/antigravity"
	"github.com/godeps/goagent/driver/interactive/claudecode"
	"github.com/godeps/goagent/driver/interactive/codebuddy"
	"github.com/godeps/goagent/driver/interactive/codex"
	"github.com/godeps/goagent/driver/interactive/copilot"
	"github.com/godeps/goagent/driver/interactive/cursor"
	"github.com/godeps/goagent/driver/interactive/devin"
	"github.com/godeps/goagent/driver/interactive/gemini"
	"github.com/godeps/goagent/driver/interactive/iflow"
	"github.com/godeps/goagent/driver/interactive/kimi"
	"github.com/godeps/goagent/driver/interactive/opencode"
	"github.com/godeps/goagent/driver/interactive/pi"
	"github.com/godeps/goagent/driver/interactive/qoder"
	"github.com/godeps/goagent/driver/interactive/reasonix"
	"github.com/godeps/goagent/driver/interactive/tmux"
	"github.com/godeps/goagent/interactive"
)

// NewRegistry returns an application-owned registry of all migrated drivers.
func NewRegistry() *interactive.Registry {
	r := &interactive.Registry{}
	for name, factory := range map[string]interactive.Factory{
		"acp":         acp.New,
		"pi":          pi.New,
		"gemini":      gemini.New,
		"codex":       codex.New,
		"codebuddy":   codebuddy.New,
		"claudecode":  claudecode.New,
		"antigravity": antigravity.New,
		"copilot":     copilot.New,
		"cursor":      cursor.New,
		"devin":       devin.New,
		"iflow":       iflow.New,
		"kimi":        kimi.New,
		"opencode":    opencode.New,
		"qoder":       qoder.New,
		"reasonix":    reasonix.New,
		"tmux":        tmux.New,
	} {
		if err := r.Register(name, factory); err != nil {
			panic(err)
		}
	}
	return r
}
