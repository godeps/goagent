// Package acp establishes a native ACP client over a subprocess. Hosts own
// request handling, approval policy, session lifecycle and stderr redaction.
package acp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	native "github.com/coder/acp-go-sdk"
	"github.com/godeps/goagent/transport/stdio"
)

// ProtocolVersion is the negotiated ACP wire version, distinct from the
// upstream generated schema release.
const ProtocolVersion = native.ProtocolVersionNumber
const SchemaVersion = native.SchemaVersion

// ValidateProtocolVersion rejects an absent or unsupported negotiated version.
// Legacy vendor adapters use this same check without requiring every vendor
// extension to be expressible in the official typed schema.
func ValidateProtocolVersion(version int) error {
	if version != ProtocolVersion {
		return fmt.Errorf("unsupported ACP protocol version %d (expected %d)", version, ProtocolVersion)
	}
	return nil
}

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
	conn.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	timeout := opts.HandshakeTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	hello, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, err := conn.Initialize(hello, native.InitializeRequest{ProtocolVersion: ProtocolVersion, ClientCapabilities: opts.Capabilities, ClientInfo: &native.Implementation{Name: "goagent", Version: "1"}})
	if err != nil {
		p.Close()
		return nil, fmt.Errorf("ACP initialize: %w", err)
	}
	if err := ValidateProtocolVersion(int(result.ProtocolVersion)); err != nil {
		_ = p.Close()
		return nil, err
	}
	return &Client{Connection: conn, Initialized: result, process: p}, nil
}
func (c *Client) Done() <-chan struct{} { return c.process.Done() }
func (c *Client) Close() error          { return c.process.Close() }
