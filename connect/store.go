// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors

// Package connect binds goim remote to one private GoAgent installation.
// The host chooses runtimes and grants explicit workspaces.
package connect

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/godeps/goagent/connect/internal/filelock"
	"github.com/godeps/goagent/connect/internal/platform"
	"github.com/godeps/goagent/connect/internal/workspaceguard"
	"github.com/godeps/goim/remote"
)

const maxStateBytes = 16 << 20

var ErrOutputLimit = errors.New("remote turn output limit reached; process must stop")

type Profile struct {
	BaseURL     string                   `json:"base_url"`
	Account     string                   `json:"account"`
	Name        string                   `json:"name"`
	Credentials remote.Credentials       `json:"credentials"`
	Enrollment  remote.EnrollmentRequest `json:"enrollment"`
	Paired      bool                     `json:"paired"`
	Agents      []string                 `json:"agents"`
	Workspaces  map[string]string        `json:"workspaces"`
}
type Journal struct {
	LocalError string             `json:"local_error,omitempty"`
	Run        remote.Run         `json:"run"`
	Intent     bool               `json:"intent"`
	Finished   bool               `json:"finished"`
	Outcome    string             `json:"outcome,omitempty"`
	EventBytes int                `json:"event_bytes"`
	EventCount int                `json:"event_count"`
	NextSeq    uint64             `json:"next_seq"`
	AckSeq     uint64             `json:"ack_seq"`
	Pending    *remote.EventBatch `json:"pending_batch,omitempty"`
	Events     []remote.Event     `json:"events"`
}
type State struct {
	Version  int               `json:"version"`
	Profile  Profile           `json:"profile"`
	PollID   string            `json:"poll_id,omitempty"`
	Active   *Journal          `json:"active,omitempty"`
	Sessions map[string]string `json:"sessions"`
}
type Store struct {
	mu    sync.Mutex
	dir   string
	state State
}
type API interface {
	Enroll(context.Context, remote.EnrollmentRequest) (remote.Device, error)
	Poll(context.Context, remote.PollRequest) (remote.PollResponse, error)
	Heartbeat(context.Context, string, remote.HeartbeatRequest) (remote.Control, error)
	AppendEvents(context.Context, string, remote.EventBatch) (remote.Receipt, error)
}

func CanonicalBase(raw string, allowHTTP bool) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return "", errors.New("invalid remote service URL")
	}
	if u.Scheme != "https" && !(allowHTTP && u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return "", errors.New("remote service requires HTTPS")
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "" {
		u.Path = "/api/agents/v1"
	}
	if !strings.HasSuffix(u.Path, "/api/agents/v1") || strings.Contains(u.Path, "..") || strings.Contains(u.Path, "//") {
		return "", errors.New("service URL must end in /api/agents/v1")
	}
	return u.String(), nil
}

// ProfileDir isolates credentials, session mappings and outbox per service/account.
func ProfileDir(root, base, account string) (string, error) {
	if root == "" || account == "" || strings.TrimSpace(account) != account || len(account) > 256 {
		return "", errors.New("data directory and exact account ID are required")
	}
	sum := sha256.Sum256([]byte(base + "\x00" + account))
	return filepath.Join(root, hex.EncodeToString(sum[:])), nil
}
func privateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0o077 != 0 {
		return errors.New("connection directory must be private (0700) and not a symlink")
	}
	return nil
}
func Open(root, base, account string) (*Store, error) {
	dir, err := ProfileDir(root, base, account)
	if err != nil {
		return nil, err
	}
	if err = privateDir(dir); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, state: State{Version: 1, Profile: Profile{BaseURL: base, Account: account}, Sessions: map[string]string{}}}
	path := filepath.Join(dir, "state.json")
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 || st.Size() > maxStateBytes {
		return nil, errors.New("connection state must be a private bounded regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&s.state); err != nil {
		return nil, err
	}
	if err = dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing connection state")
	}
	if s.state.Version != 1 || s.state.Profile.BaseURL != base || s.state.Profile.Account != account {
		return nil, errors.New("connection identity mismatch")
	}
	if s.state.Sessions == nil {
		s.state.Sessions = map[string]string{}
	}
	return s, nil
}
func (s *Store) Lock() (io.Closer, error) {
	path := filepath.Join(s.dir, "owner.lock")
	if st, err := os.Lstat(path); err == nil && (!st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0) {
		return nil, errors.New("connection lock must be private and regular")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return filelock.Acquire(path)
}

// Reload must run after obtaining the process owner lock. An earlier Open can
// be stale even when the lock acquisition itself succeeds.
func (s *Store) Reload() error {
	current := s.Snapshot()
	fresh, err := Open(filepath.Dir(s.dir), current.Profile.BaseURL, current.Profile.Account)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.state = fresh.state
	s.mu.Unlock()
	return nil
}
func (s *Store) Snapshot() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(s.state)
	var st State
	_ = json.Unmarshal(b, &st)
	return st
}
func (s *Store) update(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	var next State
	if err = json.Unmarshal(b, &next); err != nil {
		return err
	}
	if err = fn(&next); err != nil {
		return err
	}
	b, err = json.Marshal(next)
	if err != nil {
		return err
	}
	if len(b) > maxStateBytes {
		return errors.New("connection journal is full; originals retained")
	}
	if err = platform.AtomicWriteFile(filepath.Join(s.dir, "state.json"), b, 0o600); err != nil {
		return err
	}
	s.state = next
	return nil
}
func (s *Store) Configure(code, name string, agents []string, workspaces map[string]string) error {
	var declarations []remote.Agent
	seen := map[string]bool{}
	for _, a := range agents {
		if (a != "codex" && a != "claude" && a != "codebuddy" && a != "codebuddy-native") || seen[a] {
			return errors.New("agents must be unique codex, claude, codebuddy or codebuddy-native")
		}
		seen[a] = true
		caps := []string{"stream", "resume", "approval", "cancel", "kao-files-v1"}
		if a == "codex" {
			caps = append(caps, "steer", "share")
		}
		declarations = append(declarations, remote.Agent{Name: a, Capabilities: caps})
	}
	return s.ConfigureManifest(code, name, declarations, workspaces)
}

// ConfigureManifest allows an embedded host to declare its own GoAgent
// drivers. Drivers must be supplied locally through Runtime.Executor. Neither
// this manifest nor any server message can select a program on the device.
func (s *Store) ConfigureManifest(code, name string, declarations []remote.Agent, workspaces map[string]string) error {
	var agents []string
	for _, d := range declarations {
		agents = append(agents, d.Name)
	}
	return s.update(func(st *State) error {
		if st.Profile.Credentials.DeviceID != "" {
			return nil
		} // Enrollment retries must preserve the original.
		if name == "" || len(agents) == 0 || len(workspaces) == 0 {
			return errors.New("name, agents and explicit workspaces are required")
		}
		canonical := map[string]string{}
		var locations []remote.Workspace
		aliases := make([]string, 0, len(workspaces))
		for alias := range workspaces {
			aliases = append(aliases, alias)
		}
		sort.Strings(aliases)
		for _, alias := range aliases {
			path := workspaces[alias]
			if alias == "" || len(alias) > 64 || strings.ContainsAny(alias, "/\\ \t\r\n") {
				return errors.New("invalid workspace alias")
			}
			roots, err := workspaceguard.NewRoots(path)
			if err != nil {
				return err
			}
			canonical[alias] = roots.List()[0]
			if !filepath.IsAbs(path) || filepath.Dir(canonical[alias]) == canonical[alias] {
				return errors.New("select a dedicated absolute workspace")
			}
			realDir, err := filepath.EvalSymlinks(s.dir)
			if err != nil {
				return err
			}
			for _, pair := range [][2]string{{realDir, canonical[alias]}, {canonical[alias], realDir}} {
				if rel, e := filepath.Rel(pair[0], pair[1]); e == nil && (rel == "." || filepath.IsLocal(rel)) {
					return errors.New("device credentials must be outside all workspaces")
				}
			}
			locations = append(locations, remote.Workspace{ID: alias, Name: alias})
		}
		enrollment, credentials, err := remote.NewEnrollment(code, name, declarations, locations)
		if err != nil {
			return err
		}
		enrollment.ExpectedPrincipal = st.Profile.Account
		st.Profile.Name = name
		st.Profile.Agents = agents
		st.Profile.Workspaces = canonical
		st.Profile.Enrollment = enrollment
		st.Profile.Credentials = credentials
		return nil
	})
}
func (s *Store) Enroll(ctx context.Context, api API) error {
	st := s.Snapshot()
	if st.Profile.Paired {
		return nil
	}
	device, err := api.Enroll(ctx, st.Profile.Enrollment)
	if err != nil {
		return err
	}
	if device.ID != st.Profile.Credentials.DeviceID || device.PrincipalID != st.Profile.Account {
		return errors.New("enrollment returned a different device or account")
	}
	return s.update(func(st *State) error {
		st.Profile.Paired = true
		st.Profile.Enrollment.Code = ""
		st.Profile.Enrollment.Credential = ""
		return nil
	})
}
func sessionKey(run remote.Run) string {
	return run.SessionID + "\x00" + run.Agent + "\x00" + run.Workspace
}
func (s *Store) PollID() (string, error) {
	err := s.update(func(st *State) error {
		if st.PollID == "" {
			id, err := remote.NewPollID()
			if err != nil {
				return err
			}
			st.PollID = id
		}
		return nil
	})
	return s.Snapshot().PollID, err
}
func (s *Store) accept(a remote.Assignment) error {
	return s.update(func(st *State) error {
		if st.Active != nil {
			return errors.New("existing execution requires reconciliation")
		}
		if a.Run.ID == "" || a.Run.AttemptID == "" || a.Run.Fence == 0 || a.Run.DeviceID != st.Profile.Credentials.DeviceID {
			return errors.New("invalid assignment binding")
		}
		st.Active = &Journal{Run: a.Run, NextSeq: a.Run.LastSeq + 1, AckSeq: a.Run.LastSeq}
		st.PollID = ""
		return nil
	})
}
func (s *Store) append(event remote.Event) error {
	return s.update(func(st *State) error {
		j := st.Active
		if j == nil {
			return errors.New("no active execution")
		}
		if j.Finished {
			return errors.New("execution already ended")
		}
		event.Seq = j.NextSeq
		raw, err := json.Marshal(event)
		if err != nil {
			return err
		}
		terminal := event.Type == remote.EventCompleted || event.Type == remote.EventFailed || event.Type == remote.EventCancelled || event.Type == remote.EventUnknown
		limits := j.Run.Limits
		if terminal {
			cap := limits.MaxTerminalBytes
			if cap <= 0 || cap > 2048 {
				cap = 2048
			}
			if len(raw) > cap {
				return ErrOutputLimit
			}
		} else {
			if !validLimits(limits) {
				return errors.New("server event-budget handshake missing")
			}
			bytesCap := min(100<<10, limits.MaxRunEventBytes)
			countCap := min(1800, limits.MaxEventsPerRun)
			if j.EventBytes+len(raw) > bytesCap || j.EventCount >= countCap || len(raw) > min(24<<10, limits.MaxEventBytes) || len(event.Text) > min(16<<10, limits.MaxEventTextBytes) || len(event.Input) > min(16<<10, limits.MaxEventInputBytes) {
				return ErrOutputLimit
			}
		}
		j.EventBytes += len(raw)
		j.EventCount++
		j.NextSeq++
		j.Events = append(j.Events, event)
		if event.SessionID != "" {
			st.Sessions[sessionKey(j.Run)] = event.SessionID
		}
		switch event.Type {
		case remote.EventCompleted, remote.EventFailed, remote.EventCancelled, remote.EventUnknown:
			j.Finished = true
			j.Outcome = event.Type
		}
		return nil
	})
}
func (s *Store) intent() error {
	return s.update(func(st *State) error {
		if st.Active == nil || st.Active.Intent {
			return errors.New("execution start already attempted")
		}
		st.Active.Intent = true
		return nil
	})
}
func (s *Store) batch() (*remote.EventBatch, error) {
	err := s.update(func(st *State) error {
		j := st.Active
		if j == nil || len(j.Events) == 0 || j.Pending != nil {
			return nil
		}
		events := j.Events
		if len(events) > 64 {
			events = events[:64]
		}
		j.Pending = &remote.EventBatch{AttemptID: j.Run.AttemptID, Fence: j.Run.Fence, Events: events}
		return nil
	})
	if err != nil {
		return nil, err
	}
	j := s.Snapshot().Active
	if j == nil {
		return nil, nil
	}
	return j.Pending, nil
}
func (s *Store) ack(receipt remote.Receipt) error {
	return s.update(func(st *State) error {
		j := st.Active
		if j == nil || receipt.RunID != j.Run.ID || receipt.AttemptID != j.Run.AttemptID || receipt.AckSeq < j.AckSeq || receipt.AckSeq >= j.NextSeq {
			return errors.New("event receipt does not match persisted prefix")
		}
		if j.Pending == nil || len(j.Pending.Events) == 0 || receipt.AckSeq != j.Pending.Events[len(j.Pending.Events)-1].Seq {
			return errors.New("receipt did not acknowledge the exact original batch")
		}
		j.AckSeq = receipt.AckSeq
		j.Pending = nil
		keep := j.Events[:0]
		for _, e := range j.Events {
			if e.Seq > receipt.AckSeq {
				keep = append(keep, e)
			}
		}
		j.Events = keep
		return nil
	})
}
func (s *Store) clear() error {
	return s.update(func(st *State) error {
		j := st.Active
		if j == nil {
			return nil
		}
		if j.Outcome == remote.EventUnknown {
			return fmt.Errorf("run %s remains unknown; verify the local process has stopped, then use goagent connect reconcile --run %s --confirm-stopped with the same --server and --account", j.Run.ID, j.Run.ID)
		}
		if !j.Finished || len(j.Events) > 0 {
			return errors.New("execution remains unreconciled")
		}
		st.Active = nil
		return nil
	})
}
func (s *Store) Status() map[string]any {
	st := s.Snapshot()
	out := map[string]any{"server": st.Profile.BaseURL, "account": st.Profile.Account, "paired": st.Profile.Paired, "device_id": st.Profile.Credentials.DeviceID, "agents": st.Profile.Agents}
	var aliases []string
	for alias := range st.Profile.Workspaces {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	out["workspaces"] = aliases
	if j := st.Active; j != nil {
		out["run_id"] = j.Run.ID
		out["attempt_id"] = j.Run.AttemptID
		out["pending_events"] = len(j.Events)
		out["outcome"] = j.Outcome
		out["start_intent"] = j.Intent
	}
	return out
}
func (s *Store) authorize(run remote.Run) (string, string, error) {
	st := s.Snapshot()
	allowed := false
	for _, a := range st.Profile.Agents {
		if a == run.Agent {
			allowed = true
		}
	}
	path, ok := st.Profile.Workspaces[run.Workspace]
	if !allowed || !ok {
		return "", "", errors.New("agent or workspace is not locally authorized")
	}
	roots, err := workspaceguard.NewRoots(path)
	if err != nil {
		return "", "", err
	}
	canonical, err := roots.Authorize(path)
	if err != nil {
		return "", "", err
	}
	if canonical != path {
		return "", "", errors.New("authorized workspace path changed")
	}
	native := st.Sessions[sessionKey(run)]
	if run.NativeSessionID != "" && run.NativeSessionID != native {
		return "", "", errors.New("native session does not match this account and conversation")
	}
	return canonical, native, nil
}

func validLimits(l remote.EventLimits) bool {
	return l.MaxEventsPerRun > 0 && l.MaxRunEventBytes > 0 && l.MaxEventTextBytes > 0 && l.MaxEventInputBytes > 0 && l.MaxEventBytes >= 256 && l.MaxTerminalBytes >= 256 && l.MaxFinalEvents >= 1
}
func (s *Store) noteError(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	if len(message) > 4096 {
		message = message[:4096]
	}
	return s.update(func(st *State) error {
		if st.Active != nil {
			st.Active.LocalError = message
		}
		return nil
	})
}
