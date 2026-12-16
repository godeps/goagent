// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
package connect

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/godeps/goagent/connect/internal/platform"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godeps/goagent/runner"
	"github.com/godeps/goim/remote"
)

type serviceAPI struct {
	service                *remote.Service
	credentials            remote.Credentials
	mu                     sync.Mutex
	dropEnroll, dropEvents bool
	dropped                []byte
	cancel                 context.CancelFunc
	answer                 string
}

func (a *serviceAPI) Enroll(ctx context.Context, request remote.EnrollmentRequest) (remote.Device, error) {
	d, e := a.service.Enroll(ctx, request)
	if e != nil {
		return d, e
	}
	a.mu.Lock()
	drop := a.dropEnroll
	a.dropEnroll = false
	a.mu.Unlock()
	if drop {
		return remote.Device{}, errors.New("synthetic enrollment response lost")
	}
	return d, nil
}
func (a *serviceAPI) Poll(ctx context.Context, p remote.PollRequest) (remote.PollResponse, error) {
	return a.service.Poll(ctx, a.credentials.Token, p)
}
func (a *serviceAPI) Heartbeat(ctx context.Context, id string, p remote.HeartbeatRequest) (remote.Control, error) {
	return a.service.Heartbeat(ctx, a.credentials.Token, id, p)
}
func (a *serviceAPI) AppendEvents(ctx context.Context, id string, p remote.EventBatch) (remote.Receipt, error) {
	receipt, err := a.service.AppendEvents(ctx, a.credentials.Token, id, p)
	if err != nil {
		return receipt, err
	}
	if a.answer != "" {
		page, e := a.service.Events(ctx, remote.Principal{ID: "account-a"}, id, 0)
		if e != nil {
			return receipt, e
		}
		for _, approval := range page.Approvals {
			if approval.Decision == "" {
				_, e = a.service.Answer(ctx, remote.Principal{ID: "account-a"}, id, approval.RequestID, remote.AnswerRequest{AttemptID: approval.AttemptID, Digest: approval.Digest, Decision: a.answer})
				if e != nil {
					return receipt, e
				}
			}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	raw, _ := json.Marshal(p)
	if a.dropEvents {
		a.dropEvents = false
		a.dropped = raw
		return remote.Receipt{}, errors.New("synthetic event response lost")
	}
	if a.dropped != nil {
		if string(a.dropped) != string(raw) {
			return remote.Receipt{}, errors.New("retry changed original event batch")
		}
		a.dropped = nil
	}
	if (receipt.State == remote.StateSucceeded || receipt.State == remote.StateCancelled || receipt.State == remote.StateFailed) && a.cancel != nil {
		a.cancel()
	}
	return receipt, nil
}

type executeFunc func(context.Context, runner.Request, runner.Emitter, runner.Approver) (runner.Result, error)

func (f executeFunc) Run(ctx context.Context, r runner.Request, e runner.Emitter, a runner.Approver) (runner.Result, error) {
	return f(ctx, r, e, a)
}
func setup(t *testing.T) (*Store, *serviceAPI, *remote.Service, string) {
	t.Helper()
	return setupLimits(t, remote.Limits{})
}
func setupLimits(t *testing.T, limits remote.Limits) (*Store, *serviceAPI, *remote.Service, string) {
	t.Helper()
	ctx := context.Background()
	fs := newTestRemoteStore(t)
	svc, e := remote.NewService(fs, remote.Options{Namespace: "connect-test", LeaseDuration: time.Minute, Limits: limits})
	if e != nil {
		t.Fatal(e)
	}
	pairing, e := svc.CreatePairing(ctx, remote.Principal{ID: "account-a"}, remote.PairingRequest{Name: "test"})
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	store, e := Open(root, "https://kao.test/api/agents/v1", "account-a")
	if e != nil {
		t.Fatal(e)
	}
	if e = store.Configure(pairing.Code, "test-device", []string{"codex"}, map[string]string{"repo": t.TempDir()}); e != nil {
		t.Fatal(e)
	}
	api := &serviceAPI{service: svc, credentials: store.Snapshot().Profile.Credentials}
	if e = store.Enroll(ctx, api); e != nil {
		t.Fatal(e)
	}
	return store, api, svc, root
}
func createRun(t *testing.T, store *Store, svc *remote.Service, session string) remote.Run {
	t.Helper()
	key, e := remote.NewRunKey()
	if e != nil {
		t.Fatal(e)
	}
	run, e := svc.CreateRun(context.Background(), remote.Principal{ID: "account-a"}, remote.CreateRunRequest{IdempotencyKey: key, DeviceID: store.Snapshot().Profile.Credentials.DeviceID, Agent: "codex", Workspace: "repo", SessionID: session, Prompt: "synthetic protocol fixture"})
	if e != nil {
		t.Fatal(e)
	}
	return run
}
func runtimeFor(store *Store, api API, executor Executor) *Runtime {
	return &Runtime{Store: store, API: api, Executor: executor, Env: map[string]string{}, CommandHook: func(*exec.Cmd) error { return nil }, StopProcess: func(*exec.Cmd) error { return nil }, Interval: 5 * time.Millisecond}
}
func TestProfileServiceAccountIsolationAndPrivateState(t *testing.T) {
	store, _, _, root := setup(t)
	one := store.Snapshot()
	for _, pair := range [][2]string{{"https://other.test/api/agents/v1", "account-a"}, {"https://kao.test/api/agents/v1", "account-b"}} {
		other, e := Open(root, pair[0], pair[1])
		if e != nil {
			t.Fatal(e)
		}
		if other.dir == store.dir || other.Snapshot().Profile.Credentials.Token != "" {
			t.Fatal("profile identity crossed")
		}
	}
	raw, _ := json.Marshal(store.Status())
	if strings.Contains(string(raw), one.Profile.Credentials.Token) || strings.Contains(string(raw), "synthetic protocol fixture") {
		t.Fatal("status exposed private contents")
	}
	info, e := os.Stat(filepath.Join(store.dir, "state.json"))
	if e != nil || !platform.Private(filepath.Join(store.dir, "state.json"), info) {
		t.Fatal("state is not private", e)
	}
	lock, e := store.Lock()
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Close()
	if second, e := store.Lock(); e == nil {
		second.Close()
		t.Fatal("two local connection owners")
	}
}
func TestLostEnrollmentResponsePreservesCredentials(t *testing.T) {
	store, api, svc, root := setup(t)
	// Reconstruct an unconfirmed enrollment with a fresh pairing.
	pair, e := svc.CreatePairing(context.Background(), remote.Principal{ID: "account-a"}, remote.PairingRequest{Name: "second"})
	if e != nil {
		t.Fatal(e)
	}
	fresh, e := Open(filepath.Join(root, "fresh"), store.Snapshot().Profile.BaseURL, "account-a")
	if e != nil {
		t.Fatal(e)
	}
	if e = fresh.Configure(pair.Code, "second", []string{"codex"}, map[string]string{"repo": t.TempDir()}); e != nil {
		t.Fatal(e)
	}
	before := fresh.Snapshot().Profile.Credentials
	api.credentials = before
	api.dropEnroll = true
	if e = fresh.Enroll(context.Background(), api); e == nil {
		t.Fatal("missing synthetic ACK loss")
	}
	reopened, e := Open(filepath.Join(root, "fresh"), store.Snapshot().Profile.BaseURL, "account-a")
	if e != nil {
		t.Fatal(e)
	}
	if reopened.Snapshot().Profile.Credentials != before {
		t.Fatal("identity changed after response loss")
	}
	if e = reopened.Enroll(context.Background(), api); e != nil {
		t.Fatal(e)
	}
}
func TestLostEventReceiptRetriesOriginalWithoutReexecution(t *testing.T) {
	store, api, svc, _ := setup(t)
	run := createRun(t, store, svc, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	api.dropEvents = true
	api.cancel = cancel
	count := 0
	executor := executeFunc(func(ctx context.Context, r runner.Request, emit runner.Emitter, _ runner.Approver) (runner.Result, error) {
		count++
		if err := emit(runner.Event{Type: remote.EventStarted, SessionID: "native-fixture"}); err != nil {
			return runner.Result{}, err
		}
		if err := emit(runner.Event{Type: remote.EventText, Text: "streamed fixture"}); err != nil {
			return runner.Result{}, err
		}
		return runner.Result{State: runner.Completed, SessionID: "native-fixture", Stopped: true}, nil
	})
	err := runtimeFor(store, api, executor).Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("executions=%d", count)
	}
	page, e := svc.Events(context.Background(), remote.Principal{ID: "account-a"}, run.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	if len(page.Events) != 3 || page.Run.State != remote.StateSucceeded {
		t.Fatalf("unexpected persisted events: %+v", page)
	}
	if store.Snapshot().Active != nil {
		t.Fatal("acked terminal outbox was not cleared")
	}
}
func TestRestartWithStartIntentNeverReexecutes(t *testing.T) {
	store, api, svc, root := setup(t)
	run := createRun(t, store, svc, "")
	id, e := store.PollID()
	if e != nil {
		t.Fatal(e)
	}
	response, e := api.Poll(context.Background(), remote.PollRequest{ID: id})
	if e != nil {
		t.Fatal(e)
	}
	if e = store.accept(*response.Assignment); e != nil {
		t.Fatal(e)
	}
	if e = store.intent(); e != nil {
		t.Fatal(e)
	}
	if e = store.append(remote.Event{Type: remote.EventStarted}); e != nil {
		t.Fatal(e)
	}
	reopened, e := Open(root, store.Snapshot().Profile.BaseURL, "account-a")
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	executor := executeFunc(func(context.Context, runner.Request, runner.Emitter, runner.Approver) (runner.Result, error) {
		count++
		return runner.Result{State: runner.Completed, Stopped: true}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if e = runtimeFor(reopened, api, executor).Run(ctx); e == nil {
		t.Fatal("uncertain execution did not stop")
	}
	actual, e := svc.Run(context.Background(), remote.Principal{ID: "account-a"}, run.ID)
	if e != nil {
		t.Fatal(e)
	}
	if count != 0 || actual.State != remote.StateUnknown {
		t.Fatalf("executions=%d state=%s", count, actual.State)
	}
}
func TestApprovalWaitsForExactAttemptAndInput(t *testing.T) {
	store, api, svc, _ := setup(t)
	run := createRun(t, store, svc, "")
	api.answer = "deny"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	api.cancel = cancel
	seen := false
	executor := executeFunc(func(ctx context.Context, _ runner.Request, emit runner.Emitter, approve runner.Approver) (runner.Result, error) {
		if e := emit(runner.Event{Type: remote.EventStarted}); e != nil {
			return runner.Result{}, e
		}
		allow, e := approve(ctx, runner.ApprovalRequest{ID: "tool-1", Tool: "Bash", Input: json.RawMessage(`{"command":"pwd"}`)})
		if e != nil {
			return runner.Result{}, e
		}
		if allow {
			return runner.Result{}, errors.New("deny became allow")
		}
		seen = true
		return runner.Result{State: runner.Completed, Stopped: true}, nil
	})
	err := runtimeFor(store, api, executor).Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	page, e := svc.Events(context.Background(), remote.Principal{ID: "account-a"}, run.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	if !seen || len(page.Approvals) != 1 || page.Approvals[0].Decision != "deny" {
		t.Fatal("approval was not bound and applied")
	}
}
func TestWorkspaceSymlinkReplacementAndForeignSessionRejected(t *testing.T) {
	store, _, _, _ := setup(t)
	state := store.Snapshot()
	run := remote.Run{Agent: "codex", Workspace: "repo", SessionID: "logical", NativeSessionID: "foreign-native"}
	if _, _, e := store.authorize(run); e == nil {
		t.Fatal("foreign native session accepted")
	}
	path := state.Profile.Workspaces["repo"]
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(t.TempDir(), path); e != nil {
		t.Skip(e)
	}
	run.NativeSessionID = ""
	if _, _, e := store.authorize(run); e == nil {
		t.Fatal("workspace symlink replacement accepted")
	}
}

func TestRuntimeResumesOnlyBoundLocalNativeSession(t *testing.T) {
	store, api, service, _ := setup(t)
	first := createRun(t, store, service, "")
	for turn := 0; turn < 2; turn++ {
		if turn == 1 {
			createRun(t, store, service, first.SessionID)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		api.cancel = cancel
		expected := ""
		if turn == 1 {
			expected = "native-continuation"
		}
		executor := executeFunc(func(_ context.Context, request runner.Request, emit runner.Emitter, _ runner.Approver) (runner.Result, error) {
			if request.SessionID != expected {
				t.Errorf("native binding=%q want=%q", request.SessionID, expected)
			}
			if err := emit(runner.Event{Type: remote.EventStarted, SessionID: "native-continuation"}); err != nil {
				return runner.Result{}, err
			}
			return runner.Result{State: runner.Completed, SessionID: "native-continuation", Stopped: true}, nil
		})
		err := runtimeFor(store, api, executor).Run(ctx)
		cancel()
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}
func TestLocalOutputLimitStopsBeforeUnsendableEvent(t *testing.T) {
	store, api, service, _ := setup(t)
	run := createRun(t, store, service, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	api.cancel = cancel
	executor := executeFunc(func(_ context.Context, _ runner.Request, emit runner.Emitter, _ runner.Approver) (runner.Result, error) {
		if err := emit(runner.Event{Type: remote.EventStarted}); err != nil {
			return runner.Result{}, err
		}
		for n := 0; n < 2000; n++ {
			if err := emit(runner.Event{Type: remote.EventText, Text: strings.Repeat("x", 8000)}); err != nil {
				return runner.Result{State: runner.Unknown, Stopped: true}, err
			}
		}
		return runner.Result{State: runner.Completed, Stopped: true}, nil
	})
	err := runtimeFor(store, api, executor).Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	page, err := service.Events(context.Background(), remote.Principal{ID: "account-a"}, run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Run.State != remote.StateFailed {
		t.Fatalf("output limit state=%s", page.Run.State)
	}
}
