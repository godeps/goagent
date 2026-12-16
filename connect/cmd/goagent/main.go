// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	remoteconnect "github.com/godeps/goagent/connect"

	"github.com/godeps/goim/remote"
	"os/signal"
)

type workspaceFlags map[string]string

func (f *workspaceFlags) String() string { return "alias=/absolute/path" }
func (f *workspaceFlags) Set(value string) error {
	alias, path, ok := strings.Cut(value, "=")
	if !ok || alias == "" || !filepath.IsAbs(path) {
		return errors.New("workspace must be alias=/absolute/path")
	}
	if *f == nil {
		*f = map[string]string{}
	}
	if _, ok := (*f)[alias]; ok {
		return errors.New("duplicate workspace alias")
	}
	(*f)[alias] = path
	return nil
}
func connectUsage(out io.Writer) {
	fmt.Fprintln(out, `goagent connect register|start|share|status|reconcile [options]
  --server URL       Kao base URL, or full /api/agents/v1 URL
  --account ID       exact account ID displayed by Kao pairing
  --data-dir DIR     private connection storage (profiles isolated by service/account)
register:
  --name NAME        local device alias
  --agents LIST      codex,claude,codebuddy (only explicitly selected installed CLIs)
  --workspace alias=/absolute/path  repeatable local execution grants
  --consent          authorize remote prompts, output and native tool approvals
  pairing code is read from stdin; retry preserves the original enrollment
start:
  own this connection and execute one native turn at a time
reconcile:
  --run ID --confirm-stopped
  after locally verifying the agent and its children have stopped, reconcile one run
  preserves an existing server outcome or records failed for an unknown outcome
  preserves original events; does not start a replacement or claim success
status:
  print credential-free local state; safe while run is active
  --allow-http       explicit loopback-only development endpoint

share --alias name [--link project-grant] [--duration 1h] [--session logicalID] [--control] starts a local Codex console with time-limited remote sharing.
  /unshare detaches without closing, /share reconnects, /quit ends the console.
A turn with an uncertain previous process is never automatically restarted.`)
}
func connectCommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		connectUsage(stdout)
		return 0
	}
	command := args[0]
	if command == "register" {
		command = "pair"
	}
	if command == "start" {
		command = "run"
	}
	if command != "share" && command != "pair" && command != "run" && command != "status" && command != "reconcile" {
		fmt.Fprintln(stderr, "unknown connect command")
		return 2
	}
	f := flag.NewFlagSet("connect "+command, flag.ContinueOnError)
	f.SetOutput(stderr)
	server := f.String("server", "", "Kao service URL")
	account := f.String("account", "", "exact account ID")
	name := f.String("name", "", "device alias")
	agents := f.String("agents", "codex", "installed agents (codex, claude, codebuddy, codebuddy-native)")
	dataDir := f.String("data-dir", "", "private storage root")
	consent := f.Bool("consent", false, "authorize remote agent execution")
	runID := f.String("run", "", "exact unresolved run ID")
	confirmStopped := f.Bool("confirm-stopped", false, "confirm the original agent and all child processes have stopped after checking them")
	allowHTTP := f.Bool("allow-http", false, "allow loopback HTTP for local development")
	alias := f.String("alias", "", "authorized workspace alias")
	duration := f.Duration("duration", time.Hour, "share duration, maximum 24h")
	linkID := f.String("link", "", "Kao project authorization ID for sharing")
	control := f.Bool("control", false, "allow remote input and cancellation of the shared session")
	session := f.String("session", "", "previously bound logical session")
	var workspaces workspaceFlags
	f.Var(&workspaces, "workspace", "alias=/absolute/path")
	if err := f.Parse(args[1:]); err != nil {
		return 2
	}
	if f.NArg() != 0 {
		fmt.Fprintln(stderr, "unexpected positional argument")
		return 2
	}
	if *dataDir == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		*dataDir = filepath.Join(dir, "goagent", "connect")
	}
	base, err := remoteconnect.CanonicalBase(*server, *allowHTTP)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	store, err := remoteconnect.Open(*dataDir, base, *account)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if command == "status" {
		if err = json.NewEncoder(stdout).Encode(store.Status()); err != nil {
			return 1
		}
		return 0
	}
	if command == "reconcile" {
		if !*confirmStopped || *runID == "" {
			fmt.Fprintln(stderr, "reconcile requires --run and --confirm-stopped after verifying the original agent and all child processes have stopped")
			return 2
		}
		state := store.Snapshot()
		attemptID := ""
		if state.Active != nil {
			attemptID = state.Active.Run.AttemptID
		}
		client, e := remote.NewClient(base, state.Profile.Credentials, remote.ClientOptions{AllowHTTP: *allowHTTP})
		if e != nil {
			fmt.Fprintln(stderr, e)
			return 1
		}
		result, e := remoteconnect.Reconcile(ctx, store, client, remoteconnect.ReconcileOptions{BaseURL: base, Account: *account, RunID: *runID, AttemptID: attemptID, ConfirmStopped: *confirmStopped})
		if e != nil {
			fmt.Fprintln(stderr, "reconciliation failed; original state retained:", e)
			return 1
		}
		switch result.Outcome {
		case "manual_failed":
			fmt.Fprintln(stdout, "Recorded failed after your manual stop confirmation; the original outcome was unconfirmed. No replacement process was started.")
		case "already_terminal":
			fmt.Fprintf(stdout, "Server had already recorded %s; original events were preserved after your manual stop confirmation. No replacement process was started.\n", result.State)
		default:
			fmt.Fprintln(stderr, "unexpected reconciliation result")
			return 1
		}
		return 0
	}
	if command == "pair" {
		chosen := strings.Split(*agents, ",")
		for i := range chosen {
			chosen[i] = strings.TrimSpace(chosen[i])
		}
		code := func() (string, error) {
			fmt.Fprintln(stderr, "Enter pairing code from Kao:")
			line, e := bufio.NewReader(io.LimitReader(stdin, 1025)).ReadString('\n')
			if (e != nil && !errors.Is(e, io.EOF)) || len(line) > 1024 {
				return "", errors.New("pairing code missing or too long")
			}
			return line, nil
		}
		e := store.Register(ctx, remoteconnect.Registration{Name: *name, Agents: chosen, Workspaces: workspaces, Code: code, Consent: *consent, AllowLoopbackHTTP: *allowHTTP})
		if e != nil {
			fmt.Fprintln(stderr, "registration:", e)
			return 1
		}
		fmt.Fprintln(stdout, "Paired. Run goagent connect start with the same --server and --account.")
		return 0
	}
	if command == "share" {
		if e := console(ctx, store, *alias, *session, *linkID, *control, *allowHTTP, *duration); e != nil {
			fmt.Fprintln(stderr, e)
			return 1
		}
		return 0
	}
	if err = store.Start(ctx, *allowHTTP); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(stderr, "connection stopped:", err)
		return 1
	}
	return 0
}

func main() {
	args := os.Args[1:]
	if handled, code := remoteconnect.RunJobChild(args); handled {
		os.Exit(code)
	}
	if len(args) > 0 && args[0] == "connect" {
		args = args[1:]
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := connectCommand(ctx, args, os.Stdin, os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}
