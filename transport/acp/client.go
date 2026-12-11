// Package acp establishes a native ACP client over a subprocess. Hosts own
// request handling, approval policy, session lifecycle and stderr redaction.
package acp

import (
	"context"
	"errors"
	"fmt"
	"time"

	native "github.com/coder/acp-go-sdk"
	"github.com/godeps/goagent/transport/stdio"
)

type Options struct {
	Process          stdio.Options
	Handler          native.Client
	Capabilities     native.ClientCapabilities
	HandshakeTimeout time.Duration
}

type Client struct {
	Connection  *native.ClientSideConnection
	Initialized native.InitializeResponse
	process     *stdio.Process
}

func Dial(ctx context.Context, opts Options) (*Client, error) {
	if opts.Handler == nil {
		return nil, errors.New("ACP client handler is required")
	}
	p, err := stdio.Start(ctx, opts.Process)
	if err != nil {
		return nil, fmt.Errorf("start ACP subprocess: %w", err)
	}
	conn := native.NewClientSideConnection(opts.Handler, p.Input, p.Output)
	timeout := opts.HandshakeTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	hello, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, err := conn.Initialize(hello, native.InitializeRequest{ProtocolVersion: native.ProtocolVersionNumber, ClientCapabilities: opts.Capabilities})
	if err != nil {
		p.Close()
		return nil, fmt.Errorf("ACP initialize: %w", err)
	}
	return &Client{Connection: conn, Initialized: result, process: p}, nil
}
func (c *Client) Done() <-chan struct{} { return c.process.Done() }
func (c *Client) Close() error          { return c.process.Close() }
