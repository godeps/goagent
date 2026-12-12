package gopi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/goagent"
	native "github.com/godeps/goagent/driver/gopi"
	"github.com/godeps/goagent/interactive"
)

func fixturePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestMultimodalNativeWireReplay(t *testing.T) {
	var calls atomic.Int32
	pngData := fixturePNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		raw, _ := json.Marshal(body)
		for _, want := range []string{"image_url", "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData), "marker-9D7F", "report.txt", "sha256"} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("missing native wire value %s", want[:min(len(want), 32)])
			}
		}
		calls.Add(1)
		reply(w, "attachment read")
	}))
	defer srv.Close()
	cfg := config(srv.URL)
	cfg.Model.ImageEnabled = true
	a := newAgent(t, Options{Config: cfg, Scope: "multimodal", Binding: "fixture"})
	req := interactive.TurnRequest{Prompt: "read the image and document", MessageID: "attachments", Images: []interactive.ImageAttachment{{MimeType: "image/png", Data: pngData}}, Files: []interactive.FileAttachment{{MimeType: "text/plain", FileName: "report.txt", Data: []byte("marker-9D7F")}}, RequiredCapabilities: []goagent.Capability{goagent.ImageInput, goagent.FileInput}}
	first, err := interactive.RunTurn(t.Context(), a, req, nil, nil)
	if err != nil || first.Terminal.Content != "attachment read" {
		t.Fatalf("%+v %v", first, err)
	}
	req.SessionID = first.SessionID
	replay, err := interactive.RunTurn(t.Context(), a, req, nil, nil)
	if err != nil || replay.Terminal.Content != "attachment read" || calls.Load() != 1 {
		t.Fatalf("replay %+v %v calls=%d", replay, err, calls.Load())
	}
	req.Files[0].Data = []byte("changed")
	if _, err = interactive.RunTurn(t.Context(), a, req, nil, nil); err == nil || calls.Load() != 1 {
		t.Fatal("changed attachment replayed")
	}
}

func TestAttachmentBoundariesAndExtractor(t *testing.T) {
	data := fixturePNG(t)
	if _, err := native.UserMessage(t.Context(), "", []interactive.ImageAttachment{{MimeType: "image/jpeg", Data: data}}, nil, true, nil); !errors.Is(err, native.ErrAttachment) {
		t.Fatal("mismatched media type accepted")
	}
	if _, err := native.UserMessage(t.Context(), "", []interactive.ImageAttachment{{MimeType: "image/png", Data: data}}, nil, false, nil); !errors.Is(err, native.ErrAttachment) {
		t.Fatal("text model accepted image")
	}
	for _, name := range []string{"../notes.txt", "/etc/passwd", "x\\y"} {
		if _, err := native.UserMessage(t.Context(), "", nil, []interactive.FileAttachment{{FileName: name, MimeType: "text/plain", Data: []byte("text")}}, false, nil); !errors.Is(err, native.ErrAttachment) {
			t.Fatalf("path %q accepted", name)
		}
	}
	f := interactive.FileAttachment{FileName: "fixture.pdf", MimeType: "application/pdf", Data: []byte("binary document fixture")}
	if _, err := native.UserMessage(t.Context(), "", nil, []interactive.FileAttachment{f}, false, nil); !errors.Is(err, native.ErrAttachment) {
		t.Fatal("unsupported binary silently ignored")
	}
	m, err := native.UserMessage(t.Context(), "", nil, []interactive.FileAttachment{f}, false, func(ctx context.Context, x interactive.FileAttachment) (string, error) {
		if !bytes.Equal(x.Data, f.Data) {
			t.Fatal("extractor lost bytes")
		}
		return "extracted fixture", nil
	})
	if err != nil || !strings.Contains(m.Content, "extracted fixture") {
		t.Fatalf("extractor: %v", err)
	}
}

func waitGoal(t *testing.T, s interactive.AgentSession) interactive.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case ev, ok := <-s.Events():
			if !ok {
				t.Fatal("unexpected EOF")
			}
			if !ev.Autonomous {
				t.Fatal("goal event not marked autonomous")
			}
			if ev.Type == interactive.EventPermissionRequest {
				if err := s.RespondPermission(ev.RequestID, interactive.PermissionResult{Behavior: "deny"}); err != nil {
					t.Fatal(err)
				}
			}
			if ev.Done {
				return ev
			}
		}
	}
}
func TestAutonomousGoalMultiRoundAndReplay(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			reply(w, `{"status":"continue","summary":"first checkpoint"}`)
		case 2:
			reply(w, `{"status":"complete","summary":"objective reported complete"}`)
		default:
			t.Error("goal duplicated model call")
			reply(w, `{"status":"complete","summary":"unexpected"}`)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "goal.sqlite")
	store, db, e := native.OpenSQLite(t.Context(), path)
	if e != nil {
		t.Fatal(e)
	}
	opts := Options{Config: config(srv.URL), Scope: "goals", Binding: "fixture", Store: store, Authorize: func(context.Context, string) error { return nil }, MaxGoalRounds: 4}
	a := newAgent(t, opts)
	s, e := a.StartSession(t.Context(), "")
	if e != nil {
		t.Fatal(e)
	}
	goal := s.(interactive.GoalController)
	if e = goal.StartGoal(interactive.GoalRequest{ID: "goal1", Objective: "fixture objective", MaxRounds: 3}); e != nil {
		t.Fatal(e)
	}
	terminal := waitGoal(t, s)
	if terminal.Type != interactive.EventResult || terminal.Metadata["completion_evidence"] != "model_report" || goal.GoalStatus() != "completed" || calls.Load() != 2 {
		t.Fatalf("goal: %+v calls=%d", terminal, calls.Load())
	}
	identity := s.(interactive.AgentGoalIdentityProvider).GoalSessionIdentity()
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	if e = a.Stop(); e != nil {
		t.Fatal(e)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	store, db, e = native.OpenSQLite(t.Context(), path)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	opts.Store = store
	b := newAgent(t, opts)
	s, e = b.ResumeGoalSession(t.Context(), identity)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	goal = s.(interactive.GoalController)
	if goal.GoalStatus() != "completed" {
		t.Fatal("durable status not restored")
	}
	if e = goal.ResumeGoal("goal1"); e != nil {
		t.Fatal(e)
	}
	terminal = waitGoal(t, s)
	if terminal.Type != interactive.EventResult || calls.Load() != 2 {
		t.Fatalf("goal replay %+v calls=%d", terminal, calls.Load())
	}
}
func TestGoalRoundLimitAndInvalidCompletion(t *testing.T) {
	for _, tc := range []struct {
		name, report string
		want         error
		status       string
	}{
		{"bounded", `{"status":"continue","summary":"not done"}`, ErrGoalBudget, "budget_exhausted"},
		{"malformed", "done, trust me", ErrGoalFormat, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); reply(w, tc.report) }))
			defer srv.Close()
			a := newAgent(t, Options{Config: config(srv.URL), Scope: "goals", Binding: "fixture", MaxGoalRounds: 1})
			s, e := a.StartSession(t.Context(), "")
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			goal := s.(interactive.GoalController)
			if e = goal.StartGoal(interactive.GoalRequest{ID: "goal", Objective: "fixture", MaxRounds: 1}); e != nil {
				t.Fatal(e)
			}
			ev := waitGoal(t, s)
			if ev.Type != interactive.EventError || !errors.Is(ev.Error, tc.want) || goal.GoalStatus() != tc.status || calls.Load() != 1 {
				t.Fatalf("terminal %+v status=%s", ev, goal.GoalStatus())
			}
		})
	}
}
func TestGoalRecoveryAtCommittedRound(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			reply(w, `{"status":"continue","summary":"first done"}`)
			return
		}
		reply(w, `{"status":"complete","summary":"resumed"}`)
	}))
	defer srv.Close()
	a := newAgent(t, Options{Config: config(srv.URL), Scope: "goals", Binding: "fixture", MaxGoalRounds: 3})
	sess, e := a.StartSession(t.Context(), "")
	if e != nil {
		t.Fatal(e)
	}
	s := sess.(*session)
	// Emulate interruption after committing round one but before admitting the
	// next round. Same model, binding, native conversation and task ledger.
	p := goalPlan{ID: "pending", Objective: "recover fixture", Rounds: 3}
	if _, e = s.runTurn(t.Context(), roundMessage(p, 1, native.Message{}), roundID(p.ID, 1)); e != nil {
		t.Fatal(e)
	}
	id := s.id
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	sess, e = a.StartSession(t.Context(), id)
	if e != nil {
		t.Fatal(e)
	}
	defer sess.Close()
	goal := sess.(interactive.GoalController)
	if goal.GoalStatus() != "blocked" {
		t.Fatal("unfinished goal not detected")
	}
	if e = sess.Send("unrelated", "other", nil, nil); e != nil {
		t.Fatal(e)
	}
	select {
	case ev := <-sess.Events():
		if !errors.Is(ev.Error, ErrGoalIncomplete) {
			t.Fatalf("new input not blocked: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing error")
	}
	if e = goal.ResumeGoal(p.ID); e != nil {
		t.Fatal(e)
	}
	ev := waitGoal(t, sess)
	if ev.Type != interactive.EventResult || calls.Load() != 2 || ev.Metadata["goal_round"] != 2 {
		t.Fatalf("resume %+v calls=%d", ev, calls.Load())
	}
}

func TestGoalToolApprovalAndReplay(t *testing.T) {
	var calls, effects atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			toolReply(w, "save")
		case 2:
			reply(w, `{"status":"continue","summary":"receipt observed"}`)
		case 3:
			reply(w, `{"status":"complete","summary":"verified objective"}`)
		default:
			t.Error("unexpected provider request")
			reply(w, `{"status":"complete","summary":"unexpected"}`)
		}
	}))
	defer srv.Close()
	a := newAgent(t, Options{Config: config(srv.URL), Scope: "goal-tools", Binding: "fixture", MaxGoalRounds: 2, Catalog: toolCatalog(), RequireApproval: true, Execute: func(_ context.Context, _ native.ToolRef, in native.ToolIntent) (native.ToolResult, error) {
		if in.Name != "save" {
			t.Error("unexpected tool")
		}
		effects.Add(1)
		return native.ToolResult{Content: "receipt"}, nil
	}})
	s, e := a.StartSession(t.Context(), "")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	goal := s.(interactive.GoalController)
	if e = goal.StartGoal(interactive.GoalRequest{ID: "tool-goal", Objective: "save once", MaxRounds: 2}); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var approvals int
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case ev, ok := <-s.Events():
			if !ok || !ev.Autonomous {
				t.Fatal("goal stream invalid")
			}
			if ev.Type == interactive.EventPermissionRequest {
				approvals++
				if effects.Load() != 0 {
					t.Fatal("effect before approval")
				}
				if e = s.RespondPermission(ev.RequestID, interactive.PermissionResult{Behavior: "allow"}); e != nil {
					t.Fatal(e)
				}
			}
			if ev.Done {
				if ev.Type != interactive.EventResult || approvals != 1 || calls.Load() != 3 || effects.Load() != 1 {
					t.Fatalf("goal failed: %+v approvals=%d calls=%d effects=%d", ev, approvals, calls.Load(), effects.Load())
				}
				if e = goal.ResumeGoal("tool-goal"); e != nil {
					t.Fatal(e)
				}
				again := waitGoal(t, s)
				if again.Type != interactive.EventResult || calls.Load() != 3 || effects.Load() != 1 {
					t.Fatal("goal replay repeated effects")
				}
				return
			}
		}
	}
}
