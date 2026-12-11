// Package claude exposes the native SDK query entrypoint without rewriting
// host tool, auth, prompt, environment or permission configuration.
package claude

import (
	"context"
	native "github.com/godeps/claude-agent-sdk-go"
	"github.com/godeps/claude-agent-sdk-go/types"
)

func Query(ctx context.Context, prompt string, opts *types.ClaudeAgentOptions) (<-chan types.Message, error) {
	return native.Query(ctx, prompt, opts)
}
func NewClient(ctx context.Context, opts *types.ClaudeAgentOptions) (*native.Client, error) {
	return native.NewClient(ctx, opts)
}
