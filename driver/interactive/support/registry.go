package support

import "github.com/godeps/goagent/interactive"

var registry interactive.Registry

type AgentFactory = interactive.Factory

func RegisterAgent(name string, factory AgentFactory) {
	if err := registry.Register(name, factory); err != nil {
		panic(err)
	}
}
func CreateAgent(name string, opts map[string]any) (Agent, error) { return registry.Create(name, opts) }
func ListRegisteredAgents() []string                              { return registry.Names() }
