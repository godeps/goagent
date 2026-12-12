package gopi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/godeps/goagent"
	native "github.com/godeps/goagent/driver/gopi"
	"github.com/godeps/goagent/interactive"
)

// TestLiveNativeGoPI is opt-in and bounded. It uses only the explicitly
// supplied test endpoint/model/credential file; no CLI or account discovery.
// The operator is responsible for the endpoint's model/account authorization.
func TestLiveNativeGoPI(t *testing.T) {
	if os.Getenv("GOAGENT_GOPI_LIVE") != "1" {
		t.Skip("explicit real model fixture required")
	}
	endpoint, model := os.Getenv("GOAGENT_GOPI_LIVE_ENDPOINT"), os.Getenv("GOAGENT_GOPI_LIVE_MODEL")
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || model == "" {
		t.Fatal("valid explicitly authorized endpoint and model required")
	}
	key := ""
	keyless := os.Getenv("GOAGENT_GOPI_LIVE_KEYLESS") == "1"
	if keyless && (os.Getenv("GOAGENT_GOPI_LIVE_KEY_FILE") != "" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" && u.Hostname() != "localhost")) {
		t.Fatal("explicit keyless fixture requires a loopback endpoint and no key file")
	}
	if path := os.Getenv("GOAGENT_GOPI_LIVE_KEY_FILE"); path != "" {
		info, e := os.Lstat(path)
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			t.Fatal("private regular key file required")
		}
		raw, e := os.ReadFile(path)
		if e != nil {
			t.Fatal("test key unavailable")
		}
		key = strings.TrimSpace(string(raw))
		if key == "" {
			t.Fatal("test key empty")
		}
	} else if !keyless {
		t.Fatal("explicit keyless loopback mode or an authorized key file required")
	}
	vision := os.Getenv("GOAGENT_GOPI_LIVE_VISION") == "1"
	cfg := native.Config{Model: native.ModelConfig{Name: model, BaseURL: endpoint, APIKey: key, API: native.OpenAI, ImageEnabled: vision}, MaxSteps: 4, MaxTools: 4, Timeout: 90 * time.Second}
	if raw := os.Getenv("GOAGENT_GOPI_LIVE_REQUEST_PARAMETERS"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg.Model.RequestParameters); err != nil {
			t.Fatal("invalid explicit model request parameters")
		}
	}
	a := newAgent(t, Options{Config: cfg, Scope: "authorized-live-fixture", Binding: "explicit-model-and-test-grant", MaxGoalRounds: 3})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	var random [8]byte
	if _, e := rand.Read(random[:]); e != nil {
		t.Fatal(e)
	}
	nonce := "FILE-" + strings.ToUpper(hex.EncodeToString(random[:]))
	start := time.Now()
	req := interactive.TurnRequest{MessageID: "file", Prompt: "Read the attached text file. Return only its identifier exactly as written, without quotes.", Files: []interactive.FileAttachment{{FileName: "identifier.txt", MimeType: "text/plain", Data: []byte(nonce)}}, RequiredCapabilities: []goagent.Capability{goagent.FileInput}}
	r, e := interactive.RunTurn(ctx, a, req, nil, nil)
	if e != nil || r.State != interactive.TurnCompleted || strings.TrimSpace(r.Terminal.Content) != nonce {
		if keyless {
			t.Logf("local fixture: state=%s error=%v text=%q", r.State, e, r.Terminal.Content)
		}
		t.Fatal("real native file inference failed")
	}
	req.SessionID = r.SessionID
	replay, e := interactive.RunTurn(ctx, a, req, nil, nil)
	if e != nil || replay.Terminal.Content != r.Terminal.Content {
		t.Fatal("real native replay failed")
	}
	t.Logf("file input and native replay: PASS (%s), model=%s", time.Since(start).Round(time.Millisecond), model)
	if vision {
		r, e := interactive.RunTurn(ctx, a, interactive.TurnRequest{MessageID: "image", Prompt: "Identify the dominant color in this image. Reply with exactly one English color word.", Images: []interactive.ImageAttachment{{MimeType: "image/png", Data: fixturePNG(t)}}, RequiredCapabilities: []goagent.Capability{goagent.ImageInput}}, nil, nil)
		if e != nil || r.State != interactive.TurnCompleted || !strings.EqualFold(strings.TrimSpace(r.Terminal.Content), "red") {
			t.Fatal("real native vision inference failed")
		}
		t.Log("image input: PASS")
	} else {
		t.Log("image inference not run: explicitly supplied model is text-only")
	}
	s, e := a.StartSession(ctx, "")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	goal := s.(interactive.GoalController)
	e = goal.StartGoal(interactive.GoalRequest{ID: "goal-live", Objective: "Compute 17+25 over two rounds. On round 1 you MUST report status continue with summary '17+25'. On round 2 report status complete with summary '42'. Each response must be exactly a JSON object using the status and summary fields specified by the goal controller.", MaxRounds: 2})
	if e != nil {
		t.Fatal(e)
	}
	for {
		select {
		case <-ctx.Done():
			t.Fatal("real goal timed out")
		case ev, ok := <-s.Events():
			if !ok {
				t.Fatal("goal stream ended")
			}
			if ev.Done {
				if ev.Type != interactive.EventResult || ev.Metadata["goal_round"] != 2 || strings.TrimSpace(ev.Content) != "42" {
					if keyless {
						t.Logf("local goal: event=%s error=%v content=%q round=%v", ev.Type, ev.Error, ev.Content, ev.Metadata["goal_round"])
					}
					t.Fatal("real goal did not satisfy two-round objective")
				}
				t.Log("two-round autonomous goal: PASS")
				return
			}
		}
	}
}
