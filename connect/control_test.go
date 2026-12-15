// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
package connect

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/godeps/goagent/runner"
	"github.com/godeps/goim/remote"
)

func TestApprovalJSONPreservesLargeIntegers(t *testing.T) {
	if sameJSON(json.RawMessage(`{"amount":9007199254740992}`), json.RawMessage(`{"amount":9007199254740993}`)) {
		t.Fatal("distinct integers became one approval")
	}
	if !sameJSON(json.RawMessage(`{"b":2, "a":1}`), json.RawMessage(`{"a":1,"b":2}`)) {
		t.Fatal("object key order changed an identical request")
	}
}

type controlAPI struct {
	*serviceAPI
	mutate     func(remote.Control) remote.Control
	blockFirst bool
	once       sync.Once
	blocked    chan struct{}
}

func (a *controlAPI) Heartbeat(ctx context.Context, id string, request remote.HeartbeatRequest) (remote.Control, error) {
	c, err := a.serviceAPI.Heartbeat(ctx, id, request)
	if err == nil && a.mutate != nil {
		c = a.mutate(c)
	}
	return c, err
}
func (a *controlAPI) AppendEvents(ctx context.Context, id string, batch remote.EventBatch) (remote.Receipt, error) {
	block := false
	if a.blockFirst {
		a.once.Do(func() { block = true; close(a.blocked) })
	}
	if block {
		<-ctx.Done()
		return remote.Receipt{}, ctx.Err()
	}
	return a.serviceAPI.AppendEvents(ctx, id, batch)
}
func TestCancelInControlWinsOverStaleAllow(t *testing.T) {
	store, base, service, _ := setup(t)
	createRun(t, store, service, "")
	api := &controlAPI{serviceAPI: base, mutate: func(c remote.Control) remote.Control {
		if len(c.Approvals) > 0 {
			c.CancelRequested = true
			for i := range c.Approvals {
				c.Approvals[i].Decision = "allow"
			}
		}
		return c
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	base.cancel = cancel
	allowed := false
	executor := executeFunc(func(ctx context.Context, _ runner.Request, emit runner.Emitter, approve runner.Approver) (runner.Result, error) {
		if err := emit(runner.Event{Type: remote.EventStarted}); err != nil {
			return runner.Result{}, err
		}
		value, err := approve(ctx, runner.ApprovalRequest{ID: "request-nonce", Tool: "Bash", Input: json.RawMessage(`{"command":"pwd"}`)})
		allowed = value
		if err == nil {
			return runner.Result{State: runner.Failed, Stopped: true}, errors.New("cancel did not interrupt approval")
		}
		return runner.Result{State: runner.Cancelled, Stopped: true}, err
	})
	err := runtimeFor(store, api, executor).Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if allowed {
		t.Fatal("cancelled control response authorized a tool")
	}
}
func TestStalledUploadDoesNotBlockRemoteCancellation(t *testing.T) {
	store, base, service, _ := setup(t)
	run := createRun(t, store, service, "")
	api := &controlAPI{serviceAPI: base, blockFirst: true, blocked: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	base.cancel = cancel
	stopped := make(chan struct{})
	executor := executeFunc(func(ctx context.Context, _ runner.Request, emit runner.Emitter, _ runner.Approver) (runner.Result, error) {
		if err := emit(runner.Event{Type: remote.EventStarted}); err != nil {
			return runner.Result{}, err
		}
		<-ctx.Done()
		close(stopped)
		return runner.Result{State: runner.Cancelled, Stopped: true}, ctx.Err()
	})
	result := make(chan error, 1)
	go func() { result <- runtimeFor(store, api, executor).Run(ctx) }()
	select {
	case <-api.blocked:
	case <-ctx.Done():
		t.Fatal("upload never started")
	}
	start := time.Now()
	if _, err := service.CancelRun(context.Background(), remote.Principal{ID: "account-a"}, run.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("cancel was blocked by event upload")
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancellation exceeded control loop bound")
	}
	if err := <-result; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	actual, err := service.Run(context.Background(), remote.Principal{ID: "account-a"}, run.ID)
	if err != nil || actual.State != remote.StateCancelled {
		t.Fatalf("late started/cancel was not reconciled: state=%s err=%v", actual.State, err)
	}
}

type missingBudgetAPI struct{ *serviceAPI }

func (a missingBudgetAPI) Poll(ctx context.Context, p remote.PollRequest) (remote.PollResponse, error) {
	response, err := a.serviceAPI.Poll(ctx, p)
	if response.Assignment != nil {
		response.Assignment.Run.Limits = remote.EventLimits{}
	}
	return response, err
}
func TestMissingBudgetRefusesNativeExecution(t *testing.T) {
	store, base, service, _ := setup(t)
	createRun(t, store, service, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	base.cancel = cancel
	calls := 0
	executor := executeFunc(func(context.Context, runner.Request, runner.Emitter, runner.Approver) (runner.Result, error) {
		calls++
		return runner.Result{State: runner.Completed}, nil
	})
	err := runtimeFor(store, missingBudgetAPI{base}, executor).Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("missing negotiated budget still started native process")
	}
}
func TestRestartBeforeIntentReportsKnownNotStarted(t *testing.T) {
	store, api, service, root := setup(t)
	run := createRun(t, store, service, "")
	id, err := store.PollID()
	if err != nil {
		t.Fatal(err)
	}
	assignment, err := api.Poll(context.Background(), remote.PollRequest{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.accept(*assignment.Assignment); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, store.Snapshot().Profile.BaseURL, "account-a")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	api.cancel = cancel
	calls := 0
	executor := executeFunc(func(context.Context, runner.Request, runner.Emitter, runner.Approver) (runner.Result, error) {
		calls++
		return runner.Result{}, nil
	})
	err = runtimeFor(reopened, api, executor).Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	actual, err := service.Run(context.Background(), remote.Principal{ID: "account-a"}, run.ID)
	if err != nil || actual.State != remote.StateFailed || calls != 0 {
		t.Fatalf("pre-intent recovery state=%s calls=%d err=%v", actual.State, calls, err)
	}
}

func TestNegotiatedSmallServerBudgetStopsAndReportsFailure(t *testing.T) {
	store, api, service, _ := setupLimits(t, remote.Limits{MaxRunEventBytes: 1024, MaxEventsPerRun: 2})
	run := createRun(t, store, service, "")
	if run.Limits.MaxRunEventBytes != 1024 || run.Limits.MaxEventsPerRun != 2 {
		t.Fatal("server did not freeze small budget")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	api.cancel = cancel
	executor := executeFunc(func(_ context.Context, _ runner.Request, emit runner.Emitter, _ runner.Approver) (runner.Result, error) {
		if err := emit(runner.Event{Type: remote.EventStarted}); err != nil {
			return runner.Result{}, err
		}
		if err := emit(runner.Event{Type: remote.EventText, Text: "within budget"}); err != nil {
			return runner.Result{}, err
		}
		err := emit(runner.Event{Type: remote.EventText, Text: "must not be appended or sent"})
		if !errors.Is(err, ErrOutputLimit) {
			t.Errorf("limit error=%v", err)
		}
		return runner.Result{State: runner.Unknown, Stopped: true}, err
	})
	err := runtimeFor(store, api, executor).Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	page, err := service.Events(context.Background(), remote.Principal{ID: "account-a"}, run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Run.State != remote.StateFailed || len(page.Events) != 3 {
		t.Fatalf("small budget stranded a stopped worker: %+v", page)
	}
}

func TestRuntimeReloadsIntentAfterObtainingOwnerLock(t *testing.T) {
	store, api, service, root := setup(t)
	run := createRun(t, store, service, "")
	pollID, err := store.PollID()
	if err != nil {
		t.Fatal(err)
	}
	response, err := api.Poll(context.Background(), remote.PollRequest{ID: pollID})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.accept(*response.Assignment); err != nil {
		t.Fatal(err)
	}
	// This process observed the profile before another owner persisted its start.
	stale, err := Open(root, store.Snapshot().Profile.BaseURL, "account-a")
	if err != nil {
		t.Fatal(err)
	}
	lock, err := store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if err = store.intent(); err != nil {
		t.Fatal(err)
	}
	if err = store.append(remote.Event{Type: remote.EventStarted}); err != nil {
		t.Fatal(err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	calls := 0
	executor := executeFunc(func(context.Context, runner.Request, runner.Emitter, runner.Approver) (runner.Result, error) {
		calls++
		return runner.Result{}, nil
	})
	if err = runtimeFor(stale, api, executor).Run(ctx); err == nil {
		t.Fatal("uncertain real start was treated as known not started")
	}
	actual, err := service.Run(context.Background(), remote.Principal{ID: "account-a"}, run.ID)
	if err != nil || actual.State != remote.StateUnknown || calls != 0 {
		t.Fatalf("stale intent recovery state=%s calls=%d err=%v", actual.State, calls, err)
	}
}
func TestUnconfirmedProcessCannotBecomeTerminalSuccess(t *testing.T) {
	store, api, service, _ := setup(t)
	run := createRun(t, store, service, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	executor := executeFunc(func(_ context.Context, _ runner.Request, emit runner.Emitter, _ runner.Approver) (runner.Result, error) {
		if err := emit(runner.Event{Type: remote.EventStarted}); err != nil {
			return runner.Result{}, err
		}
		return runner.Result{State: runner.Completed, Stopped: false}, nil
	})
	if err := runtimeFor(store, api, executor).Run(ctx); err == nil {
		t.Fatal("unconfirmed process silently released")
	}
	actual, err := service.Run(context.Background(), remote.Principal{ID: "account-a"}, run.ID)
	if err != nil || actual.State != remote.StateUnknown {
		t.Fatalf("unconfirmed process state=%s err=%v", actual.State, err)
	}
}

type shortLeaseAPI struct {
	*serviceAPI
	mu      sync.Mutex
	initial bool
}

func (a *shortLeaseAPI) Heartbeat(ctx context.Context, id string, request remote.HeartbeatRequest) (remote.Control, error) {
	a.mu.Lock()
	first := !a.initial
	a.initial = true
	a.mu.Unlock()
	if !first {
		<-ctx.Done()
		return remote.Control{}, ctx.Err()
	}
	c, err := a.serviceAPI.Heartbeat(ctx, id, request)
	if err == nil {
		c.Run.LeaseUntil = time.Now().Add(100 * time.Millisecond)
	}
	return c, err
}
func TestLeaseWatchdogStopsWhenControlRequestStalls(t *testing.T) {
	store, base, service, _ := setup(t)
	createRun(t, store, service, "")
	api := &shortLeaseAPI{serviceAPI: base}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	base.cancel = cancel
	start := time.Now()
	executor := executeFunc(func(ctx context.Context, _ runner.Request, emit runner.Emitter, _ runner.Approver) (runner.Result, error) {
		if err := emit(runner.Event{Type: remote.EventStarted}); err != nil {
			return runner.Result{}, err
		}
		<-ctx.Done()
		return runner.Result{State: runner.Cancelled, Stopped: true}, ctx.Err()
	})
	err := runtimeFor(store, api, executor).Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("stalled heartbeat outlived the local lease watchdog")
	}
}
