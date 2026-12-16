// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors

package connect

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/godeps/goagent/connect/internal/platform"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/godeps/goim/remote"
)

const (
	ReconcileManualFailed    = "manual_failed"
	ReconcileAlreadyTerminal = "already_terminal"
	reconcileFailureText     = "Manual reconciliation: the user confirmed the original agent and all child processes have stopped. The original execution result remains unconfirmed."
	maxReconcileBytes        = 2*maxStateBytes + (64 << 10)
)

// ReconcileOptions names one previously displayed execution. ConfirmStopped is
// an explicit human attestation, not an assertion that GoAgent inspected or killed
// any process. AttemptID may be empty only for an already-cleared, completed
// receipt; that branch performs no API requests or state mutation.
type ReconcileOptions struct {
	BaseURL        string
	Account        string
	RunID          string
	AttemptID      string
	ConfirmStopped bool
}

// ReconcileResult distinguishes a new human-confirmed failure from a terminal
// state already recorded by the server. Neither outcome means this function
// executed an agent or independently verified a process tree.
type ReconcileResult struct {
	RunID             string
	AttemptID         string
	State             string
	Outcome           string
	AlreadyReconciled bool
}

type reconciliationReceipt struct {
	Version            int           `json:"version"`
	BaseURL            string        `json:"base_url"`
	Account            string        `json:"account"`
	DeviceID           string        `json:"device_id"`
	RunID              string        `json:"run_id"`
	AttemptID          string        `json:"attempt_id"`
	Fence              uint64        `json:"fence"`
	ConfirmedStoppedAt time.Time     `json:"confirmed_stopped_at"`
	Stage              string        `json:"stage"`
	Outcome            string        `json:"outcome,omitempty"`
	Original           Journal       `json:"original"`
	FinalEvent         *remote.Event `json:"final_event,omitempty"`
	ServerRun          remote.Run    `json:"server_run"`
	Archived           *Journal      `json:"archived,omitempty"`
	ArchiveDigest      string        `json:"archive_digest,omitempty"`
}

// Reconcile preserves original outbox events, then reports a known-stopped
// failure on the same attempt. It never launches, kills, retries or reports
// success for a native process. Every uncertain network/write result leaves the
// durable execution and its exact pending batch available for the next call.
func Reconcile(ctx context.Context, store *Store, api API, options ReconcileOptions) (ReconcileResult, error) {
	var empty ReconcileResult
	if !options.ConfirmStopped {
		return empty, errors.New("explicit --confirm-stopped is required: confirm the original agent and every child process have stopped")
	}
	if store == nil || api == nil {
		return empty, errors.New("reconciliation requires a private store and device API")
	}
	if options.BaseURL == "" || options.Account == "" || !reconcileID(options.RunID) || (options.AttemptID != "" && !reconcileID(options.AttemptID)) {
		return empty, errors.New("invalid reconciliation identity")
	}
	owner, err := store.Lock()
	if err != nil {
		return empty, fmt.Errorf("cannot reconcile while a connection owner is active: %w", err)
	}
	defer owner.Close()
	if err = store.Reload(); err != nil {
		return empty, err
	}
	st := store.Snapshot()
	if !st.Profile.Paired || st.Profile.BaseURL != options.BaseURL || st.Profile.Account != options.Account {
		return empty, errors.New("reconciliation service or account does not match the private profile")
	}
	files, err := openReconcileFiles(store)
	if err != nil {
		return empty, err
	}
	defer files.Close()
	name := reconcileName(options)
	receipt, err := readReconciliation(files, name)
	if err != nil {
		return empty, err
	}
	if receipt != nil {
		if err = validateReconciliation(receipt, st.Profile, options); err != nil {
			return empty, err
		}
	}
	if st.Active == nil {
		if receipt != nil && receipt.Stage == "done" {
			return reconciliationResult(receipt, true), nil
		}
		return empty, errors.New("no matching unresolved execution or completed reconciliation receipt")
	}
	if options.AttemptID == "" || !reconcileScope(st.Active.Run, st.Profile, options) {
		return empty, errors.New("reconciliation run or attempt does not match the current execution")
	}
	if err = validateReconcileJournal(st.Active); err != nil {
		return empty, err
	}
	if receipt != nil && receipt.Stage == "done" {
		if err = clearReconciled(store, receipt); err != nil {
			return empty, err
		}
		return reconciliationResult(receipt, true), nil
	}
	control, err := reconcileControl(ctx, api, st.Active.Run)
	if err != nil {
		return empty, err
	}
	if receipt == nil {
		receipt = &reconciliationReceipt{Version: 1, BaseURL: options.BaseURL, Account: options.Account, DeviceID: st.Profile.Credentials.DeviceID, RunID: st.Active.Run.ID, AttemptID: st.Active.Run.AttemptID, Fence: st.Active.Run.Fence, ConfirmedStoppedAt: time.Now().UTC(), Stage: "pending", Original: *st.Active}
		if err = writeReconciliation(files, name, receipt); err != nil {
			return empty, err
		}
	}
	if control.Run.Terminal() {
		return reconcileTerminal(ctx, store, api, files, name, receipt, control.Run)
	}
	// Only an uncertain prior start may acquire a new manual failure. An existing
	// known outcome is replayable here only if this same receipt prepared it.
	if receipt.FinalEvent == nil {
		if !st.Active.Intent || (st.Active.Finished && st.Active.Outcome != remote.EventUnknown) {
			return empty, errors.New("execution is not an unknown start intent")
		}
		for _, event := range st.Active.Events {
			if event.Type == remote.EventCompleted || event.Type == remote.EventFailed || event.Type == remote.EventCancelled {
				return empty, errors.New("original outbox contains a known outcome; use normal recovery")
			}
		}
		if !validLimits(st.Active.Run.Limits) || st.Active.Run.Limits != control.Run.Limits {
			return empty, errors.New("frozen event budget is missing or does not match the server")
		}
		if err := replayReconciliationOutbox(ctx, store, api); err != nil {
			return empty, err
		}
		current := store.Snapshot().Active
		control, err = reconcileControl(ctx, api, current.Run)
		if err != nil {
			return empty, err
		}
		if control.Run.Terminal() {
			return reconcileTerminal(ctx, store, api, files, name, receipt, control.Run)
		}
		if current.Outcome == remote.EventUnknown && current.Run.Limits.MaxFinalEvents < 2 {
			return empty, errors.New("no reserved slot remains for a known-stopped outcome; original journal retained")
		}
		event := remote.Event{Seq: current.NextSeq, Type: remote.EventFailed, Text: reconcileFailureText}
		raw, _ := json.Marshal(event)
		if len(raw) > min(2048, current.Run.Limits.MaxTerminalBytes) {
			return empty, errors.New("manual failure exceeds the frozen terminal budget; original journal retained")
		}
		receipt.FinalEvent = &event
		// Commit the exact final-event intent before changing the journal. A crash at
		// either boundary can append/replay only this same event and sequence.
		if err = writeReconciliation(files, name, receipt); err != nil {
			return empty, err
		}
	}
	if err = appendReconciliationFailure(store, receipt); err != nil {
		return empty, err
	}
	if err = replayReconciliationOutbox(ctx, store, api); err != nil {
		return empty, err
	}
	control, err = reconcileControl(ctx, api, store.Snapshot().Active.Run)
	if err != nil {
		return empty, err
	}
	if !control.Run.Terminal() {
		return empty, errors.New("server has not confirmed a terminal reconciliation outcome")
	}
	return reconcileTerminal(ctx, store, api, files, name, receipt, control.Run)
}

func reconcileID(id string) bool {
	if len(id) != 32 {
		return false
	}
	raw, err := hex.DecodeString(id)
	return err == nil && hex.EncodeToString(raw) == id
}
func reconcileScope(run remote.Run, profile Profile, options ReconcileOptions) bool {
	return run.ID == options.RunID && run.AttemptID == options.AttemptID && run.DeviceID == profile.Credentials.DeviceID && run.Fence != 0
}
func sameReconcileRun(a, b remote.Run) bool {
	return a.ID == b.ID && a.AttemptID == b.AttemptID && a.Fence == b.Fence && a.DeviceID == b.DeviceID && a.Agent == b.Agent && a.Workspace == b.Workspace && a.SessionID == b.SessionID
}
func reconcileControl(ctx context.Context, api API, run remote.Run) (remote.Control, error) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	control, err := api.Heartbeat(cctx, run.ID, remote.HeartbeatRequest{AttemptID: run.AttemptID, Fence: run.Fence})
	if err != nil {
		return remote.Control{}, fmt.Errorf("cannot verify the exact remote execution: %w", err)
	}
	if !sameReconcileRun(run, control.Run) {
		return remote.Control{}, errors.New("remote reconciliation execution binding changed")
	}
	switch control.Run.State {
	case remote.StateClaimed, remote.StateRunning, remote.StateUnknown, remote.StateSucceeded, remote.StateFailed, remote.StateCancelled:
	default:
		return remote.Control{}, errors.New("remote execution is not a claimed attempt")
	}
	return control, nil
}
func validateReconcileJournal(j *Journal) error {
	if j.NextSeq == 0 || j.AckSeq >= j.NextSeq || j.NextSeq-j.AckSeq-1 != uint64(len(j.Events)) {
		return errors.New("invalid original reconciliation sequence")
	}
	for i, event := range j.Events {
		if event.Seq != j.AckSeq+uint64(i)+1 {
			return errors.New("original reconciliation outbox has a gap")
		}
	}
	if j.Pending != nil {
		if j.Pending.AttemptID != j.Run.AttemptID || j.Pending.Fence != j.Run.Fence || len(j.Pending.Events) == 0 || len(j.Pending.Events) > len(j.Events) {
			return errors.New("original pending batch binding is invalid")
		}
		a, _ := json.Marshal(j.Pending.Events)
		b, _ := json.Marshal(j.Events[:len(j.Pending.Events)])
		if !bytes.Equal(a, b) {
			return errors.New("original pending batch no longer matches its outbox")
		}
	}
	return nil
}
func replayReconciliationOutbox(ctx context.Context, store *Store, api API) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		current := store.Snapshot().Active
		if current == nil {
			return errors.New("reconciliation execution disappeared")
		}
		if len(current.Events) == 0 {
			if current.Pending != nil {
				return errors.New("pending batch has no original outbox")
			}
			return nil
		}
		if err := validateReconcileJournal(current); err != nil {
			return err
		}
		batch, err := store.batch()
		if err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		receipt, err := api.AppendEvents(cctx, current.Run.ID, *batch)
		cancel()
		if err != nil {
			return fmt.Errorf("original outbox remains unacknowledged; retry the same reconciliation: %w", err)
		}
		if err = store.ack(receipt); err != nil {
			return err
		}
	}
}
func appendReconciliationFailure(store *Store, receipt *reconciliationReceipt) error {
	event := *receipt.FinalEvent
	return store.update(func(st *State) error {
		j := st.Active
		if j == nil || !sameReconcileRun(j.Run, receipt.Original.Run) {
			return errors.New("reconciliation journal binding changed")
		}
		if j.NextSeq == event.Seq+1 && j.Finished && j.Outcome == remote.EventFailed {
			if j.AckSeq == event.Seq && len(j.Events) == 0 {
				return nil
			}
			if len(j.Events) == 1 {
				actual, _ := json.Marshal(j.Events[0])
				expected, _ := json.Marshal(event)
				if bytes.Equal(actual, expected) {
					return nil
				}
			}
			return errors.New("prepared reconciliation event differs from the durable original")
		}
		if !j.Intent || j.NextSeq != event.Seq || j.AckSeq != event.Seq-1 || len(j.Events) != 0 || j.Pending != nil || (j.Finished && j.Outcome != remote.EventUnknown) {
			return errors.New("cannot append reconciliation without the exact original acknowledged prefix")
		}
		raw, _ := json.Marshal(event)
		if !validLimits(j.Run.Limits) || len(raw) > min(2048, j.Run.Limits.MaxTerminalBytes) || (j.Outcome == remote.EventUnknown && j.Run.Limits.MaxFinalEvents < 2) {
			return errors.New("reconciliation terminal budget unavailable")
		}
		j.Events = append(j.Events, event)
		j.NextSeq++
		j.EventBytes += len(raw)
		j.EventCount++
		j.Finished = true
		j.Outcome = remote.EventFailed
		return nil
	})
}
func reconcileTerminal(ctx context.Context, store *Store, api API, files *os.Root, name string, receipt *reconciliationReceipt, server remote.Run) (ReconcileResult, error) {
	var empty ReconcileResult
	current := store.Snapshot().Active
	if current == nil || !server.Terminal() || !sameReconcileRun(current.Run, server) {
		return empty, errors.New("terminal reconciliation binding changed")
	}
	outcome := ReconcileAlreadyTerminal
	// An ACK-lost manual failure is replayed byte-for-byte, even though Heartbeat
	// can already see its terminal state. Other pre-existing terminal states are
	// preserved; unsendable late originals are archived without changing AckSeq.
	if receipt.FinalEvent != nil && server.State == remote.StateFailed && server.LastSeq == receipt.FinalEvent.Seq && current.NextSeq == receipt.FinalEvent.Seq+1 && current.Finished && current.Outcome == remote.EventFailed {
		if err := replayReconciliationOutbox(ctx, store, api); err != nil {
			return empty, err
		}
		current = store.Snapshot().Active
		if current.AckSeq != receipt.FinalEvent.Seq {
			return empty, errors.New("manual terminal prefix is not acknowledged")
		}
		outcome = ReconcileManualFailed
	}
	receipt.Stage = "done"
	receipt.Outcome = outcome
	receipt.ServerRun = server
	receipt.Archived = current
	receipt.ArchiveDigest = journalDigest(current)
	if err := writeReconciliation(files, name, receipt); err != nil {
		return empty, err
	}
	if err := clearReconciled(store, receipt); err != nil {
		return empty, err
	}
	return reconciliationResult(receipt, false), nil
}
func clearReconciled(store *Store, receipt *reconciliationReceipt) error {
	return store.update(func(st *State) error {
		if st.Active == nil {
			return nil
		}
		if !sameReconcileRun(st.Active.Run, receipt.Original.Run) || journalDigest(st.Active) != receipt.ArchiveDigest {
			return errors.New("journal changed after reconciliation receipt; current record retained")
		}
		st.Active = nil
		return nil
	})
}
func reconciliationResult(receipt *reconciliationReceipt, already bool) ReconcileResult {
	return ReconcileResult{RunID: receipt.RunID, AttemptID: receipt.AttemptID, State: receipt.ServerRun.State, Outcome: receipt.Outcome, AlreadyReconciled: already}
}
func journalDigest(j *Journal) string {
	raw, _ := json.Marshal(j)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func reconcileName(options ReconcileOptions) string {
	sum := sha256.Sum256([]byte(options.BaseURL + "\x00" + options.Account + "\x00" + options.RunID))
	return hex.EncodeToString(sum[:]) + ".json"
}

func validateReconciliation(receipt *reconciliationReceipt, profile Profile, options ReconcileOptions) error {
	if receipt.Version != 1 || receipt.BaseURL != options.BaseURL || receipt.Account != options.Account || receipt.DeviceID != profile.Credentials.DeviceID || receipt.RunID != options.RunID || !reconcileID(receipt.AttemptID) || receipt.Fence == 0 || receipt.ConfirmedStoppedAt.IsZero() || (options.AttemptID != "" && options.AttemptID != receipt.AttemptID) {
		return errors.New("reconciliation receipt identity mismatch")
	}
	run := receipt.Original.Run
	if run.ID != receipt.RunID || run.AttemptID != receipt.AttemptID || run.Fence != receipt.Fence || run.DeviceID != receipt.DeviceID {
		return errors.New("reconciliation receipt original binding is invalid")
	}
	if receipt.FinalEvent != nil && (receipt.FinalEvent.Type != remote.EventFailed || receipt.FinalEvent.Text != reconcileFailureText || receipt.FinalEvent.Seq == 0) {
		return errors.New("reconciliation receipt final intent is invalid")
	}
	switch receipt.Stage {
	case "pending":
		if receipt.Outcome != "" {
			return errors.New("invalid unfinished reconciliation receipt")
		}
	case "done":
		if !receipt.ServerRun.Terminal() || !sameReconcileRun(run, receipt.ServerRun) || receipt.Archived == nil || !sameReconcileRun(run, receipt.Archived.Run) || journalDigest(receipt.Archived) != receipt.ArchiveDigest {
			return errors.New("incomplete terminal reconciliation receipt")
		}
		if receipt.Outcome != ReconcileManualFailed && receipt.Outcome != ReconcileAlreadyTerminal {
			return errors.New("invalid reconciliation outcome")
		}
		if receipt.Outcome == ReconcileManualFailed && (receipt.FinalEvent == nil || receipt.ServerRun.State != remote.StateFailed || receipt.ServerRun.LastSeq != receipt.FinalEvent.Seq || receipt.Archived.AckSeq != receipt.FinalEvent.Seq) {
			return errors.New("unacknowledged manual reconciliation receipt")
		}
	default:
		return errors.New("invalid reconciliation receipt stage")
	}
	return nil
}

// Root-relative IO and inode comparisons reject symlinks and directory swaps.
// User-supplied identifiers only contribute to a hash, never a path component.
func openReconcileFiles(store *Store) (*os.Root, error) {
	before, err := os.Lstat(store.dir)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 || !platform.Private(store.dir, before) {
		return nil, errors.New("private reconciliation directory required")
	}
	parent, err := os.OpenRoot(store.dir)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	opened, err := parent.Stat(".")
	if err != nil || !os.SameFile(before, opened) {
		return nil, errors.New("reconciliation profile directory changed")
	}
	if err = parent.Mkdir("reconciliations", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat("reconciliations")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !platform.Private(filepath.Join(parent.Name(), "reconciliations"), info) {
		return nil, errors.New("reconciliation receipts directory must be private and not a symlink")
	}
	child, err := parent.OpenRoot("reconciliations")
	if err != nil {
		return nil, err
	}
	opened, err = child.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		child.Close()
		return nil, errors.New("reconciliation receipts directory changed")
	}
	if err = syncReconcileRoot(parent); err != nil {
		child.Close()
		return nil, err
	}
	return child, nil
}
func readReconciliation(root *os.Root, name string) (*reconciliationReceipt, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !platform.Private(filepath.Join(root.Name(), name), info) || info.Size() > maxReconcileBytes {
		return nil, errors.New("reconciliation receipt must be a private bounded regular file")
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("reconciliation receipt changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxReconcileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxReconcileBytes {
		return nil, errors.New("reconciliation receipt exceeds capacity")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var receipt reconciliationReceipt
	if err = decoder.Decode(&receipt); err != nil {
		return nil, err
	}
	if err = decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing reconciliation receipt data")
	}
	return &receipt, nil
}
func writeReconciliation(root *os.Root, name string, receipt *reconciliationReceipt) error {
	if info, err := root.Lstat(name); err == nil {
		if !info.Mode().IsRegular() || !platform.Private(filepath.Join(root.Name(), name), info) {
			return errors.New("unsafe reconciliation receipt target")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	if len(raw) > maxReconcileBytes {
		return errors.New("reconciliation archive capacity exceeded")
	}
	nonce := make([]byte, 16)
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	temp := ".receipt-" + hex.EncodeToString(nonce)
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	if _, err = file.Write(raw); err != nil {
		file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = root.Rename(temp, name); err != nil {
		return err
	}
	return syncReconcileRoot(root)
}
func syncReconcileRoot(root *os.Root) error {
	// Match the existing platform.AtomicWriteFile contract: Windows does not
	// support directory fsync; a failed rename is still returned, never ignored.
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
