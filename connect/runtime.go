// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
package connect

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/godeps/goagent/runner"
	"github.com/godeps/goim/remote"
)

type Executor interface {
	Run(context.Context, runner.Request, runner.Emitter, runner.Approver) (runner.Result, error)
}

// Runtime consumes one remote turn at a time. This is a device transport owner,
// not an independent Loop scheduler. The host retains local process authority.
type Runtime struct {
	Link        *Link
	Store       *Store
	API         API
	Executor    Executor
	Env         map[string]string
	CommandHook func(*exec.Cmd) error
	StopProcess func(*exec.Cmd) error
	Interval    time.Duration
}

func (r *Runtime) interval() time.Duration {
	if r.Interval > 0 {
		return r.Interval
	}
	return time.Second
}
func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
func (r *Runtime) flush(ctx context.Context) error {
	j := r.Store.Snapshot().Active
	if j == nil || len(j.Events) == 0 {
		return nil
	}
	batch, err := r.Store.batch()
	if err != nil {
		return err
	}
	if batch == nil {
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	receipt, err := r.API.AppendEvents(callCtx, j.Run.ID, *batch)
	if err != nil {
		return err
	}
	return r.Store.ack(receipt)
}
func (r *Runtime) drain(ctx context.Context) error {
	delay := r.interval()
	for {
		j := r.Store.Snapshot().Active
		if j == nil || len(j.Events) == 0 {
			return nil
		}
		if err := r.flush(ctx); err != nil {
			if permanent(err) {
				return err
			}
			if err = wait(ctx, delay); err != nil {
				return err
			}
			delay = min(delay*2, 10*time.Second)
		}
	}
}
func permanent(err error) bool {
	status := remote.ErrorStatus(err)
	return status == 400 || status == 401 || status == 403 || status == 404 || status == 409 || status == 410 || status == 413 || status == 422
}
func (r *Runtime) Run(ctx context.Context) error {
	if r.Store == nil || r.API == nil || r.Executor == nil || r.Env == nil || r.CommandHook == nil || r.StopProcess == nil {
		return errors.New("connection runtime not configured")
	}
	owner, err := r.Store.Lock()
	if err != nil {
		return err
	}
	defer owner.Close()
	if err = r.Store.Reload(); err != nil {
		return err
	}
	if !r.Store.Snapshot().Profile.Paired {
		return errors.New("connection has not been paired")
	}
	// An old start intent is never replayed. Keep the original outbox and report
	// uncertainty; no replacement process is authorized without reconciliation.
	if j := r.Store.Snapshot().Active; j != nil {
		if !j.Finished {
			event := remote.Event{Type: remote.EventUnknown, Text: "GoAgent restarted before the local process terminal state was confirmed"}
			if !j.Intent {
				event = remote.Event{Type: remote.EventFailed, Text: "GoAgent restarted before local process start"}
			}
			if err = r.Store.append(event); err != nil {
				return err
			}
		}
		if err = r.drain(ctx); err != nil {
			return err
		}
		if err = r.Store.clear(); err != nil {
			return err
		}
	}
	delay := r.interval()
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		id, e := r.Store.PollID()
		if e != nil {
			return e
		}
		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		response, e := r.API.Poll(callCtx, remote.PollRequest{ID: id})
		cancel()
		if e != nil {
			if remote.ErrorCode(e) == "claim_expired" && r.Store.Snapshot().Active == nil {
				if e = r.Store.update(func(st *State) error { st.PollID = ""; return nil }); e != nil {
					return e
				}
				continue
			}
			if permanent(e) {
				return e
			}
			if e = wait(ctx, delay); e != nil {
				return e
			}
			delay = min(delay*2, 10*time.Second)
			continue
		}
		delay = r.interval()
		if response.Assignment == nil {
			if e = r.Store.update(func(st *State) error { st.PollID = ""; return nil }); e != nil {
				return e
			}
			if e = wait(ctx, r.interval()); e != nil {
				return e
			}
			continue
		}
		assignment := *response.Assignment
		if e = r.Store.accept(assignment); e != nil {
			return e
		}
		if !assignment.New || assignment.Run.LastSeq != 0 {
			if e = r.Store.append(remote.Event{Type: remote.EventUnknown, Text: "Existing assignment has no locally confirmed fresh start"}); e != nil {
				return e
			}
		} else {
			if e = r.execute(ctx); e != nil {
				return e
			}
		}
		// Shutdown still flushes the terminal outbox with a bounded fresh context.
		drainCtx := ctx
		done := func() {}
		if ctx.Err() != nil {
			drainCtx, done = context.WithTimeout(context.Background(), 5*time.Second)
		}
		e = r.drain(drainCtx)
		done()
		if e != nil {
			return e
		}
		if e = r.Store.clear(); e != nil {
			return e
		}
	}
}

type approvals struct {
	mu      sync.Mutex
	byID    map[string]remote.Approval
	changed chan struct{}
	sent    map[string]bool
}

func (a *approvals) update(values []remote.Approval) {
	a.mu.Lock()
	for _, v := range values {
		a.byID[v.RequestID] = v
	}
	a.mu.Unlock()
	select {
	case a.changed <- struct{}{}:
	default:
	}
}
func sameJSON(a, b json.RawMessage) bool {
	normalize := func(raw json.RawMessage) ([]byte, error) {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var value any
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
			return nil, errors.New("trailing approval input")
		}
		return json.Marshal(value)
	}
	av, ae := normalize(a)
	bv, be := normalize(b)
	return ae == nil && be == nil && bytes.Equal(av, bv)
}
func (r *Runtime) execute(ctx context.Context) error {
	run := r.Store.Snapshot().Active.Run
	if !validLimits(run.Limits) {
		return r.Store.append(remote.Event{Type: remote.EventFailed, Text: "Server event-budget handshake is missing or unsupported"})
	}
	cwd, native, err := r.Store.authorize(run)
	if err != nil {
		return r.Store.append(remote.Event{Type: remote.EventFailed, Text: "Assignment failed local workspace, agent or session authorization"})
	}
	if !run.LeaseUntil.After(time.Now()) {
		return r.Store.append(remote.Event{Type: remote.EventFailed, Text: "Lease expired before local process start"})
	}
	preflightDeadline := time.Now().Add(10 * time.Second)
	if run.LeaseUntil.Before(preflightDeadline) {
		preflightDeadline = run.LeaseUntil
	}
	callCtx, stop := context.WithDeadline(ctx, preflightDeadline)
	control, err := r.API.Heartbeat(callCtx, run.ID, remote.HeartbeatRequest{AttemptID: run.AttemptID, Fence: run.Fence})
	stop()
	if err != nil {
		return r.Store.append(remote.Event{Type: remote.EventFailed, Text: "Execution authorization unavailable before local process start"})
	}
	if control.Run.ID != run.ID || control.Run.AttemptID != run.AttemptID || control.Run.Fence != run.Fence {
		return r.Store.append(remote.Event{Type: remote.EventFailed, Text: "Execution authorization binding changed before start"})
	}
	if control.CancelRequested {
		return r.Store.append(remote.Event{Type: remote.EventCancelled, Text: "Cancelled before local process start"})
	}
	if !control.Run.LeaseUntil.After(time.Now()) {
		return r.Store.append(remote.Event{Type: remote.EventFailed, Text: "Lease expired before local process start"})
	}
	// This durable boundary is immediately before any SDK process may start.
	if err = r.Store.intent(); err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	approvalState := &approvals{byID: map[string]remote.Approval{}, changed: make(chan struct{}, 1), sent: map[string]bool{}}
	approvalState.update(control.Approvals)
	var workers sync.WaitGroup
	failures := make(chan error, 1)
	fail := func(err error) {
		select {
		case failures <- err:
		default:
		}
		cancel()
	}
	wake := make(chan struct{}, 1)
	leases := make(chan time.Time, 1)
	initialLease := control.Run.LeaseUntil

	// Uploads have their own owner. A stalled upload cannot delay cancellation,
	// approval decisions or lease expiration.
	workers.Add(1)
	go func() {
		defer workers.Done()
		ticker := time.NewTicker(r.interval())
		defer ticker.Stop()
		delay := r.interval()
		var next time.Time
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
			case <-wake:
			}
			if time.Now().Before(next) {
				continue
			}
			if err := r.flush(runCtx); err != nil {
				if permanent(err) {
					fail(err)
					return
				}
				next = time.Now().Add(delay)
				delay = min(delay*2, 10*time.Second)
			} else {
				delay = r.interval()
				next = time.Time{}
			}
		}
	}()
	// Lease expiration remains independent of both network loops.
	workers.Add(1)
	go func() {
		defer workers.Done()
		timer := time.NewTimer(time.Until(initialLease))
		defer timer.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-timer.C:
				fail(errors.New("execution_lease_expired"))
				return
			case lease := <-leases:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				remaining := time.Until(lease)
				if remaining <= 0 {
					fail(errors.New("execution_lease_expired"))
					return
				}
				timer.Reset(remaining)
			}
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		lease := initialLease
		delay := min(r.interval(), time.Until(lease)/3)
		for {
			remaining := time.Until(lease)
			if remaining <= 0 {
				fail(errors.New("execution_lease_expired"))
				return
			}
			if err := wait(runCtx, delay); err != nil {
				return
			}
			deadline := time.Now().Add(10 * time.Second)
			if lease.Before(deadline) {
				deadline = lease
			}
			cctx, done := context.WithDeadline(runCtx, deadline)
			c, e := r.API.Heartbeat(cctx, run.ID, remote.HeartbeatRequest{AttemptID: run.AttemptID, Fence: run.Fence})
			done()
			if e != nil {
				if permanent(e) {
					fail(e)
					return
				}
				delay = min(delay*2, 10*time.Second)
				continue
			}
			if c.Run.ID != run.ID || c.Run.AttemptID != run.AttemptID || c.Run.Fence != run.Fence {
				fail(errors.New("execution_binding_changed"))
				return
			}
			// A stale allow in the same response must never race ahead of cancellation.
			if c.CancelRequested {
				cancel()
				return
			}
			lease = c.Run.LeaseUntil
			delay = min(r.interval(), max(time.Until(lease)/3, time.Millisecond))
			select {
			case leases <- lease:
			default:
				select {
				case <-leases:
				default:
				}
				select {
				case leases <- lease:
				default:
				}
			}
			approvalState.update(c.Approvals)
		}
	}()
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	emit := func(e runner.Event) error {
		err := r.Store.append(remote.Event{Type: e.Type, Text: e.Text, SessionID: e.SessionID, RequestID: e.RequestID, Tool: e.Tool, Input: e.Input})
		// Normal deltas are batched by the writer timer, not sent per token.
		return err
	}
	approve := func(callbackCtx context.Context, request runner.ApprovalRequest) (bool, error) {
		if err := runCtx.Err(); err != nil {
			return false, err
		}
		if err := callbackCtx.Err(); err != nil {
			return false, err
		}
		digest := sha256.Sum256(append([]byte(request.ID+"\x00"+request.Tool+"\x00"), request.Input...))
		id := "approval_" + hex.EncodeToString(digest[:16])
		approvalState.mu.Lock()
		if !approvalState.sent[id] {
			if e := r.Store.append(remote.Event{Type: remote.EventApproval, RequestID: id, Tool: request.Tool, Input: request.Input}); e != nil {
				approvalState.mu.Unlock()
				return false, e
			}
			approvalState.sent[id] = true
		}
		approvalState.mu.Unlock()
		notify()
		for {
			if err := runCtx.Err(); err != nil {
				return false, err
			}
			if err := callbackCtx.Err(); err != nil {
				return false, err
			}
			approvalState.mu.Lock()
			decision, ok := approvalState.byID[id]
			approvalState.mu.Unlock()
			if ok && decision.Decision != "" {
				if decision.AttemptID != run.AttemptID || decision.RequestID != id || decision.Tool != request.Tool || !sameJSON(decision.Input, request.Input) {
					return false, errors.New("approval does not match exact native request")
				}
				if err := runCtx.Err(); err != nil {
					return false, err
				}
				if err := callbackCtx.Err(); err != nil {
					return false, err
				}
				switch decision.Decision {
				case "allow":
					return true, nil
				case "deny":
					return false, nil
				default:
					return false, errors.New("unknown approval decision")
				}
			}
			select {
			case <-runCtx.Done():
				return false, runCtx.Err()
			case <-callbackCtx.Done():
				return false, callbackCtx.Err()
			case <-approvalState.changed:
			}
		}
	}
	if r.Link != nil && run.Agent == "codex" {
		runCtxWithInput := runner.WithSteering(runCtx, &controls{link: r.Link, run: run})
		return r.finishExecution(runCtxWithInput, cancel, &workers, failures, run, cwd, native, emit, approve)
	}
	return r.finishExecution(runCtx, cancel, &workers, failures, run, cwd, native, emit, approve)
}
func (r *Runtime) finishExecution(runCtx context.Context, cancel context.CancelFunc, workers *sync.WaitGroup, failures chan error, run remote.Run, cwd, native string, emit runner.Emitter, approve runner.Approver) error {
	result, runErr := r.runWithFiles(runCtx, run, runner.Request{Agent: run.Agent, Prompt: run.Prompt, CWD: cwd, SessionID: native, AllowLegacyCodeBuddySession: run.Agent == "codebuddy" && native != "", Env: r.Env, CommandHook: r.CommandHook, StopProcess: r.StopProcess}, emit, approve)
	cancel()
	workers.Wait()
	typ := result.State
	if !result.Stopped {
		typ = remote.EventUnknown
	}
	if errors.Is(runErr, ErrOutputLimit) && result.Stopped {
		typ = remote.EventFailed
	}
	switch typ {
	case remote.EventCompleted, remote.EventFailed, remote.EventCancelled, remote.EventUnknown:
	default:
		typ = remote.EventUnknown
	}
	message := ""
	if runErr != nil {
		message = "Agent turn did not finish successfully"
	}
	var controlErr error
	select {
	case controlErr = <-failures:
		if typ == remote.EventCompleted {
			if result.Stopped {
				typ = remote.EventFailed
			} else {
				typ = remote.EventUnknown
			}
		}
		message = "Remote execution control failed"
	default:
	}
	if err := r.Store.noteError(errors.Join(runErr, controlErr)); err != nil {
		return err
	}
	return r.Store.append(remote.Event{Type: typ, SessionID: result.SessionID, Text: message})
}
