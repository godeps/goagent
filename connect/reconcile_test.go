// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors

package connect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/godeps/goagent/connect/internal/platform"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/godeps/goagent/connect/internal/filelock"
	"github.com/godeps/goim/remote"
)

type reconciliationAPI struct {
	API
	mu           sync.Mutex
	uploads      [][]byte
	heartbeats   int
	forbidden    int
	dropOriginal bool
	dropFinal    bool
	wrongFence   bool
}

func (a *reconciliationAPI) Enroll(context.Context, remote.EnrollmentRequest) (remote.Device, error) {
	a.mu.Lock()
	a.forbidden++
	a.mu.Unlock()
	return remote.Device{}, errors.New("reconciliation must not enroll")
}
func (a *reconciliationAPI) Poll(context.Context, remote.PollRequest) (remote.PollResponse, error) {
	a.mu.Lock()
	a.forbidden++
	a.mu.Unlock()
	return remote.PollResponse{}, errors.New("reconciliation must not claim or execute")
}
func (a *reconciliationAPI) Heartbeat(ctx context.Context, id string, request remote.HeartbeatRequest) (remote.Control, error) {
	a.mu.Lock()
	a.heartbeats++
	wrong := a.wrongFence
	a.mu.Unlock()
	control, err := a.API.Heartbeat(ctx, id, request)
	if wrong {
		control.Run.Fence++
	}
	return control, err
}
func (a *reconciliationAPI) AppendEvents(ctx context.Context, id string, batch remote.EventBatch) (remote.Receipt, error) {
	raw, _ := json.Marshal(batch)
	a.mu.Lock()
	a.uploads = append(a.uploads, raw)
	drop := false
	if len(batch.Events) > 0 && batch.Events[len(batch.Events)-1].Type == remote.EventFailed && a.dropFinal {
		a.dropFinal = false
		drop = true
	} else if len(batch.Events) > 0 && batch.Events[len(batch.Events)-1].Type == remote.EventUnknown && a.dropOriginal {
		a.dropOriginal = false
		drop = true
	}
	a.mu.Unlock()
	receipt, err := a.API.AppendEvents(ctx, id, batch)
	if err != nil {
		return receipt, err
	}
	if drop {
		return remote.Receipt{}, errors.New("synthetic reconciliation response lost after commit")
	}
	return receipt, nil
}
func (a *reconciliationAPI) counts() (int, int, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.uploads), a.heartbeats, a.forbidden
}

func unknownReconciliation(t *testing.T) (*Store, *reconciliationAPI, *remote.Service, string, ReconcileOptions) {
	t.Helper()
	store, base, service, root := setup(t)
	run := createRun(t, store, service, "")
	claim, err := store.PollID()
	if err != nil {
		t.Fatal(err)
	}
	assignment, err := base.Poll(context.Background(), remote.PollRequest{ID: claim})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.accept(*assignment.Assignment); err != nil {
		t.Fatal(err)
	}
	if err = store.intent(); err != nil {
		t.Fatal(err)
	}
	for _, event := range []remote.Event{
		{Type: remote.EventStarted, SessionID: "native-unknown"},
		{Type: remote.EventText, Text: "exact original output"},
		{Type: remote.EventApproval, RequestID: "original-request", Tool: "shell", Input: json.RawMessage(`{"command":"go test"}`)},
		{Type: remote.EventUnknown, Text: "the old native process outcome is unknown"},
	} {
		if err = store.append(event); err != nil {
			t.Fatal(err)
		}
	}
	st := store.Snapshot()
	options := ReconcileOptions{BaseURL: st.Profile.BaseURL, Account: st.Profile.Account, RunID: run.ID, AttemptID: run.AttemptID, ConfirmStopped: true}
	return store, &reconciliationAPI{API: base}, service, root, options
}
func loadReconcileReceipt(t *testing.T, store *Store, options ReconcileOptions) *reconciliationReceipt {
	t.Helper()
	files, err := openReconcileFiles(store)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	receipt, err := readReconciliation(files, reconcileName(options))
	if err != nil || receipt == nil {
		t.Fatalf("receipt: %+v %v", receipt, err)
	}
	return receipt
}
func journalJSON(t *testing.T, store *Store) []byte {
	t.Helper()
	raw, err := json.Marshal(store.Snapshot().Active)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestReconcileRequiresExplicitConfirmationAndExactScope(t *testing.T) {
	for _, name := range []string{"no-confirmation", "wrong-server", "wrong-account", "wrong-run", "wrong-attempt", "empty-attempt", "path-in-run"} {
		t.Run(name, func(t *testing.T) {
			store, api, _, _, options := unknownReconciliation(t)
			original := journalJSON(t, store)
			switch name {
			case "no-confirmation":
				options.ConfirmStopped = false
			case "wrong-server":
				options.BaseURL = "https://other.test/api/agents/v1"
			case "wrong-account":
				options.Account = "other-account"
			case "wrong-run":
				options.RunID = strings.Repeat("a", 32)
			case "wrong-attempt":
				options.AttemptID = strings.Repeat("b", 32)
			case "empty-attempt":
				options.AttemptID = ""
			case "path-in-run":
				options.RunID = "../../outside"
			}
			if _, err := Reconcile(context.Background(), store, api, options); err == nil {
				t.Fatal("unsafe reconciliation accepted")
			}
			if !bytes.Equal(original, journalJSON(t, store)) {
				t.Fatal("rejected reconciliation changed original journal")
			}
			uploads, heartbeats, forbidden := api.counts()
			if uploads != 0 || heartbeats != 0 || forbidden != 0 {
				t.Fatal("rejected scope reached remote APIs")
			}
		})
	}
}

func TestReconcileRejectsActiveOwner(t *testing.T) {
	store, api, _, _, options := unknownReconciliation(t)
	owner, err := store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	original := journalJSON(t, store)
	_, err = Reconcile(context.Background(), store, api, options)
	if !errors.Is(err, filelock.ErrLocked) {
		t.Fatalf("active owner was not enforced: %v", err)
	}
	if !bytes.Equal(original, journalJSON(t, store)) {
		t.Fatal("live owner journal changed")
	}
	if uploads, beats, _ := api.counts(); uploads != 0 || beats != 0 {
		t.Fatal("live reconciliation reached APIs")
	}
}

func TestReconcilePreservesOriginalsThenReportsOnlyHumanConfirmedFailure(t *testing.T) {
	store, api, service, _, options := unknownReconciliation(t)
	original := journalJSON(t, store)
	result, err := Reconcile(context.Background(), store, api, options)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != ReconcileManualFailed || result.State != remote.StateFailed || result.AlreadyReconciled {
		t.Fatalf("result: %+v", result)
	}
	if store.Snapshot().Active != nil {
		t.Fatal("confirmed acknowledged attempt still active")
	}
	page, err := service.Events(context.Background(), remote.Principal{ID: options.Account}, options.RunID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 5 || page.Events[1].Text != "exact original output" || page.Events[4].Type != remote.EventFailed || page.Events[4].Text != reconcileFailureText {
		t.Fatalf("original event stream changed: %+v", page)
	}
	for _, event := range page.Events {
		if event.Type == remote.EventCompleted {
			t.Fatal("manual reconciliation reported success")
		}
	}
	receipt := loadReconcileReceipt(t, store, options)
	raw, _ := json.Marshal(receipt.Original)
	if !bytes.Equal(raw, original) || receipt.Stage != "done" || receipt.Archived.AckSeq != 5 {
		t.Fatal("original journal or terminal ACK not preserved")
	}
	info, err := os.Lstat(filepath.Join(store.dir, "reconciliations", reconcileName(options)))
	if err != nil || !platform.Private(filepath.Join(store.dir, "reconciliations", reconcileName(options)), info) {
		t.Fatalf("receipt is not private: %v", err)
	}
	// Repeating a command whose successful stdout was lost needs no active journal.
	calls, beats, _ := api.counts()
	options.AttemptID = ""
	repeated, err := Reconcile(context.Background(), store, api, options)
	if err != nil || !repeated.AlreadyReconciled || repeated.AttemptID != result.AttemptID {
		t.Fatalf("idempotent result: %+v %v", repeated, err)
	}
	nowCalls, nowBeats, forbidden := api.counts()
	if calls != nowCalls || beats != nowBeats || forbidden != 0 {
		t.Fatal("completed reconciliation performed more remote work")
	}
	next := createRun(t, store, service, page.Run.SessionID)
	if next.State != remote.StateQueued {
		t.Fatal("reconciliation started another execution")
	}
}

func TestReconcileLostOriginalACKReplaysExactBatch(t *testing.T) {
	store, api, service, _, options := unknownReconciliation(t)
	api.dropOriginal = true
	if _, err := Reconcile(context.Background(), store, api, options); err == nil {
		t.Fatal("missing lost original response")
	}
	active := store.Snapshot().Active
	if active == nil || active.Pending == nil || active.AckSeq != 0 || len(active.Events) != 4 {
		t.Fatal("unacknowledged originals discarded")
	}
	receipt := loadReconcileReceipt(t, store, options)
	if receipt.FinalEvent != nil {
		t.Fatal("manual terminal prepared before original ACK")
	}
	if _, err := Reconcile(context.Background(), store, api, options); err != nil {
		t.Fatal(err)
	}
	if len(api.uploads) != 3 || !bytes.Equal(api.uploads[0], api.uploads[1]) {
		t.Fatal("original retry changed its exact batch")
	}
	page, err := service.Events(context.Background(), remote.Principal{ID: options.Account}, options.RunID, 0)
	if err != nil || len(page.Events) != 5 || page.Run.State != remote.StateFailed {
		t.Fatalf("replay result: %+v %v", page, err)
	}
}

func TestReconcileLostFinalACKReplaysExactTerminalAfterReopen(t *testing.T) {
	store, api, service, root, options := unknownReconciliation(t)
	api.dropFinal = true
	if _, err := Reconcile(context.Background(), store, api, options); err == nil {
		t.Fatal("missing lost final response")
	}
	j := store.Snapshot().Active
	if j == nil || j.Pending == nil || j.Outcome != remote.EventFailed || len(j.Events) != 1 || j.Events[0].Seq != 5 {
		t.Fatal("lost terminal ACK was not journaled")
	}
	run, err := service.Run(context.Background(), remote.Principal{ID: options.Account}, options.RunID)
	if err != nil || run.State != remote.StateFailed {
		t.Fatal("fixture final was not committed")
	}
	reopened, err := Open(root, options.BaseURL, options.Account)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Reconcile(context.Background(), reopened, api, options)
	if err != nil || result.Outcome != ReconcileManualFailed {
		t.Fatalf("recovery: %+v %v", result, err)
	}
	if len(api.uploads) != 3 || !bytes.Equal(api.uploads[1], api.uploads[2]) {
		t.Fatal("terminal retry changed original sequence or bytes")
	}
	page, err := service.Events(context.Background(), remote.Principal{ID: options.Account}, options.RunID, 0)
	if err != nil || len(page.Events) != 5 {
		t.Fatal("terminal was duplicated")
	}
	if reopened.Snapshot().Active != nil {
		t.Fatal("replayed terminal not cleared")
	}
}

func TestReconcileExistingTerminalArchivesWithoutInventingACK(t *testing.T) {
	store, api, service, _, options := unknownReconciliation(t)
	local := store.Snapshot().Active
	// A previously confirmed terminal on the server is authoritative. The late
	// local originals still need a private archive, not a fictional server ACK.
	batch := remote.EventBatch{AttemptID: local.Run.AttemptID, Fence: local.Run.Fence, Events: []remote.Event{{Seq: 1, Type: remote.EventStarted}, {Seq: 2, Type: remote.EventCompleted, Text: "previously confirmed"}}}
	if _, err := service.AppendEvents(context.Background(), store.Snapshot().Profile.Credentials.Token, options.RunID, batch); err != nil {
		t.Fatal(err)
	}
	result, err := Reconcile(context.Background(), store, api, options)
	if err != nil || result.Outcome != ReconcileAlreadyTerminal || result.State != remote.StateSucceeded {
		t.Fatalf("existing terminal: %+v %v", result, err)
	}
	receipt := loadReconcileReceipt(t, store, options)
	if receipt.Archived.AckSeq != 0 || len(receipt.Archived.Events) != 4 || receipt.FinalEvent != nil {
		t.Fatal("late originals received a fictional ACK or new outcome")
	}
	if uploads, _, _ := api.counts(); uploads != 0 {
		t.Fatal("existing terminal was overwritten")
	}
	page, err := service.Events(context.Background(), remote.Principal{ID: options.Account}, options.RunID, 0)
	if err != nil || len(page.Events) != 2 || page.Run.State != remote.StateSucceeded {
		t.Fatal("authoritative terminal changed")
	}
	options.AttemptID = strings.Repeat("c", 32)
	if _, err = Reconcile(context.Background(), store, api, options); err == nil {
		t.Fatal("completed receipt borrowed by a different attempt")
	}
}

func TestReconcileRejectedOriginalBudgetKeepsEverySequence(t *testing.T) {
	store, base, service, _ := setupLimits(t, remote.Limits{MaxEventsPerRun: 1, MaxRunEventBytes: 1024})
	run := createRun(t, store, service, "")
	claim, _ := store.PollID()
	assignment, err := base.Poll(context.Background(), remote.PollRequest{ID: claim})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.accept(*assignment.Assignment); err != nil {
		t.Fatal(err)
	}
	if err = store.intent(); err != nil {
		t.Fatal(err)
	}
	// Simulate a durable journal from a client that failed to enforce the frozen
	// budget. Reconciliation must not rewrite that rejected sequence into failure.
	if err = store.update(func(st *State) error {
		st.Active.Events = []remote.Event{{Seq: 1, Type: remote.EventStarted}, {Seq: 2, Type: remote.EventText, Text: "excess event"}, {Seq: 3, Type: remote.EventUnknown}}
		st.Active.NextSeq = 4
		st.Active.Finished = true
		st.Active.Outcome = remote.EventUnknown
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	profile := store.Snapshot().Profile
	options := ReconcileOptions{BaseURL: profile.BaseURL, Account: profile.Account, RunID: run.ID, AttemptID: run.AttemptID, ConfirmStopped: true}
	api := &reconciliationAPI{API: base}
	_, err = Reconcile(context.Background(), store, api, options)
	if remote.ErrorCode(err) != "event_capacity" {
		t.Fatalf("budget rejection hidden: %v", err)
	}
	j := store.Snapshot().Active
	if j == nil || j.AckSeq != 0 || len(j.Events) != 3 || j.Events[1].Type != remote.EventText || j.Pending == nil {
		t.Fatal("rejected original was rewritten or discarded")
	}
	receipt := loadReconcileReceipt(t, store, options)
	if receipt.FinalEvent != nil || receipt.Stage != "pending" {
		t.Fatal("failure created despite unacknowledged originals")
	}
}

func TestReconcileReloadsStateInsideOwnerLock(t *testing.T) {
	store, base, service, root := setup(t)
	stale, err := Open(root, store.Snapshot().Profile.BaseURL, "account-a")
	if err != nil {
		t.Fatal(err)
	}
	run := createRun(t, store, service, "")
	claim, _ := store.PollID()
	assignment, err := base.Poll(context.Background(), remote.PollRequest{ID: claim})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.accept(*assignment.Assignment); err != nil {
		t.Fatal(err)
	}
	if err = store.intent(); err != nil {
		t.Fatal(err)
	}
	if err = store.append(remote.Event{Type: remote.EventUnknown}); err != nil {
		t.Fatal(err)
	}
	if stale.Snapshot().Active != nil {
		t.Fatal("fixture is not stale")
	}
	profile := store.Snapshot().Profile
	options := ReconcileOptions{BaseURL: profile.BaseURL, Account: profile.Account, RunID: run.ID, AttemptID: run.AttemptID, ConfirmStopped: true}
	if _, err = Reconcile(context.Background(), stale, &reconciliationAPI{API: base}, options); err != nil {
		t.Fatal(err)
	}
	receipt := loadReconcileReceipt(t, stale, options)
	if !receipt.Original.Intent || receipt.Original.Run.ID != run.ID {
		t.Fatal("old in-memory intent was used")
	}
}

func TestReconcileReceiptSymlinksAndRemoteBindingFailClosed(t *testing.T) {
	for _, kind := range []string{"receipt", "directory", "remote-fence"} {
		t.Run(kind, func(t *testing.T) {
			store, api, _, _, options := unknownReconciliation(t)
			original := journalJSON(t, store)
			outside := filepath.Join(t.TempDir(), "outside")
			if err := os.WriteFile(outside, []byte("unchanged"), 0600); err != nil {
				t.Fatal(err)
			}
			if kind == "remote-fence" {
				api.wrongFence = true
			} else if kind == "directory" {
				if err := os.Symlink(filepath.Dir(outside), filepath.Join(store.dir, "reconciliations")); err != nil {
					t.Skip(err)
				}
			} else {
				if err := os.Mkdir(filepath.Join(store.dir, "reconciliations"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(store.dir, "reconciliations", reconcileName(options))); err != nil {
					t.Skip(err)
				}
			}
			if _, err := Reconcile(context.Background(), store, api, options); err == nil {
				t.Fatal("unsafe reconciliation accepted")
			}
			if !bytes.Equal(original, journalJSON(t, store)) {
				t.Fatal("failed reconciliation changed active intent")
			}
			raw, _ := os.ReadFile(outside)
			if string(raw) != "unchanged" {
				t.Fatal("receipt followed a symlink")
			}
			if uploads, _, _ := api.counts(); uploads != 0 {
				t.Fatal("unsafe binding uploaded original data")
			}
		})
	}
}

func TestReconcilePreparedFinalIntentSurvivesBeforeJournalAppend(t *testing.T) {
	store, api, _, _, options := unknownReconciliation(t)
	original := store.Snapshot().Active
	if err := replayReconciliationOutbox(context.Background(), store, api); err != nil {
		t.Fatal(err)
	}
	current := store.Snapshot().Active
	event := remote.Event{Seq: current.NextSeq, Type: remote.EventFailed, Text: reconcileFailureText}
	receipt := &reconciliationReceipt{Version: 1, BaseURL: options.BaseURL, Account: options.Account, DeviceID: current.Run.DeviceID, RunID: options.RunID, AttemptID: options.AttemptID, Fence: current.Run.Fence, ConfirmedStoppedAt: current.Run.CreatedAt, Stage: "pending", Original: *original, FinalEvent: &event}
	files, err := openReconcileFiles(store)
	if err != nil {
		t.Fatal(err)
	}
	if err = writeReconciliation(files, reconcileName(options), receipt); err != nil {
		t.Fatal(err)
	}
	files.Close()
	// This is the persisted boundary before appendReconciliationFailure.
	result, err := Reconcile(context.Background(), store, api, options)
	if err != nil || result.Outcome != ReconcileManualFailed {
		t.Fatalf("prepared final recovery: %+v %v", result, err)
	}
	final := loadReconcileReceipt(t, store, options)
	if final.FinalEvent.Seq != event.Seq || final.FinalEvent.Text != event.Text {
		t.Fatal("prepared terminal intent changed")
	}
}

func TestReconcileCompletedReceiptSurvivesBeforeLocalClear(t *testing.T) {
	store, api, _, _, options := unknownReconciliation(t)
	if _, err := Reconcile(context.Background(), store, api, options); err != nil {
		t.Fatal(err)
	}
	receipt := loadReconcileReceipt(t, store, options)
	// Restore precisely the journal captured immediately before successful clear.
	if err := store.update(func(st *State) error { st.Active = receipt.Archived; return nil }); err != nil {
		t.Fatal(err)
	}
	calls, beats, _ := api.counts()
	result, err := Reconcile(context.Background(), store, api, options)
	if err != nil || !result.AlreadyReconciled || store.Snapshot().Active != nil {
		t.Fatalf("completed receipt recovery: %+v %v", result, err)
	}
	nowCalls, nowBeats, _ := api.counts()
	if nowCalls != calls || nowBeats != beats {
		t.Fatal("completed receipt replay performed new network effects")
	}
}
