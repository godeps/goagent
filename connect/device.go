// Package connect provides the optional device side of a GoAgent deployment.
// Link uses the GoIM device protocol plus project-scoped Kao extensions. A
// caller chooses the server, account, working directories and execution policy.
package connect

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/godeps/goagent/runner"
	wire "github.com/godeps/goim/remote"
)

// Registration is explicit. A retry after an uncertain network result reuses
// the original local identity, including the original manifest and pairing.
type Registration struct {
	Name   string
	Agents []string
	// Manifest replaces Agents for an application-owned Runtime.Executor.
	Manifest          []wire.Agent
	Workspaces        map[string]string
	Code              func() (string, error)
	Consent           bool
	AllowLoopbackHTTP bool
}

// Register binds this private profile to one server and account. It never
// starts an agent and never accepts a workspace or executable from the server.
func (s *Store) Register(ctx context.Context, opts Registration) error {
	if !opts.Consent {
		return errors.New("local consent required")
	}
	if err := CheckPlatform(); err != nil {
		return err
	}
	lock, e := s.Lock()
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = s.Reload(); e != nil {
		return e
	}
	p := s.Snapshot().Profile
	if p.Credentials.DeviceID == "" {
		if opts.Code == nil {
			return errors.New("pairing code required")
		}
		if len(opts.Manifest) == 0 {
			if _, e = nativeExecutor(opts.Agents); e != nil {
				return e
			}
		} else if len(opts.Agents) != 0 {
			return errors.New("specify native agents or a custom manifest, not both")
		}
		code, err := opts.Code()
		if err != nil {
			return err
		}
		if len(opts.Manifest) != 0 {
			e = s.ConfigureManifest(strings.TrimSpace(code), opts.Name, opts.Manifest, opts.Workspaces)
		} else {
			e = s.Configure(strings.TrimSpace(code), opts.Name, opts.Agents, opts.Workspaces)
		}
		if e != nil {
			return e
		}
		p = s.Snapshot().Profile
	}
	c, e := wire.NewClient(p.BaseURL, p.Credentials, wire.ClientOptions{AllowHTTP: opts.AllowLoopbackHTTP})
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if p.Paired {
		if _, e = c.Device(ctx); e != nil {
			return fmt.Errorf("existing device is unavailable, use a separate private profile to enroll a new device: %w", e)
		}
		return errors.New("already registered; run start or select a different --data-dir for a separate device")
	}
	return s.Enroll(ctx, c)
}

func nativeExecutor(agents []string) (*runner.Executor, error) {
	if len(agents) == 0 {
		return nil, errors.New("no native agents selected")
	}
	e := &runner.Executor{}
	for _, agent := range agents {
		if agent != "codex" && agent != "claude" && agent != "codebuddy" && agent != "codebuddy-native" {
			return nil, errors.New("unsupported native driver")
		}
		command := agent
		if agent == "codebuddy-native" {
			command = "codebuddy"
		}
		path, err := exec.LookPath(command)
		if err != nil {
			return nil, fmt.Errorf("configured local CLI is unavailable: %s", agent)
		}
		switch agent {
		case "codex":
			e.CodexPath = path
		case "claude":
			e.ClaudePath = path
		case "codebuddy", "codebuddy-native":
			if err := probeCodeBuddy(path); err != nil {
				return nil, err
			}
			e.CodeBuddyPath = path
		}
	}
	return e, nil
}

// Probe the exact local CLI and controlled PATH before persisting a device
// grant. The version check does not contact the model or expose stderr.
func probeCodeBuddy(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = []string{}
	for k, v := range RemoteEnvironment() {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if e := PrepareRemoteCommand(cmd); e != nil {
		return e
	}
	err := cmd.Run()
	stop := StopRemoteCommand(cmd)
	if err != nil || stop != nil {
		return errors.New("CodeBuddy CLI readiness check failed; verify the executable and supported Node.js in the device PATH")
	}
	return nil
}

// Start runs a registered native device. Use Runtime directly to supply an
// application-owned executor instead. There is never a local execution fallback.
func (s *Store) Start(ctx context.Context, allowLoopbackHTTP bool) error {
	if e := CheckPlatform(); e != nil {
		return e
	}
	p := s.Snapshot().Profile
	if !p.Paired {
		return errors.New("register this device first")
	}
	executor, e := nativeExecutor(p.Agents)
	if e != nil {
		return e
	}
	c, e := wire.NewClient(p.BaseURL, p.Credentials, wire.ClientOptions{AllowHTTP: allowLoopbackHTTP})
	if e != nil {
		return e
	}
	device := Runtime{Link: NewLink(s, allowLoopbackHTTP), Store: s, API: c, Executor: executor, Env: RemoteEnvironment(), CommandHook: PrepareRemoteCommand, StopProcess: StopRemoteCommand}
	return device.Run(ctx)
}
