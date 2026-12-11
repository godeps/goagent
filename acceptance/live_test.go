// Package acceptance exercises the public SDK against explicitly selected live
// agent installations. It never logs model responses, credentials or native IDs.
package acceptance

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godeps/goagent/driver/interactive/all"
	"github.com/godeps/goagent/interactive"
)

type liveProfile struct {
	name, binary string
	options      map[string]any
}

var profiles = []liveProfile{
	{"codex", "codex", map[string]any{"backend": "app_server", "mode": "suggest"}},
	{"claudecode", "claude", map[string]any{"mode": "default"}},
	{"antigravity", "agy", map[string]any{"mode": "default", "timeout_mins": 2, "env": map[string]string{"AGY_CLI_DISABLE_AUTO_UPDATE": "true"}}},
	{"pi", "pi", map[string]any{"mode": "default", "rpc": true}},
	{"codebuddy", "codebuddy", map[string]any{"mode": "default", "tools": []string{}}},
	{"qoder", "qodercli", map[string]any{"mode": "default"}},
	{"iflow", "iflow", map[string]any{"mode": "default"}},
}

type turnEvidence struct {
	duration                     time.Duration
	events, input, output, cache int
}

// classify returns a fixed, non-sensitive diagnostic category.
func classify(err error) string {
	if err == nil {
		return "unspecified"
	}
	msg := strings.ToLower(err.Error())
	for _, p := range []struct {
		label   string
		needles []string
	}{
		{"authentication", []string{"unauthorized", "not logged", "not authenticated", "authentication", "api key", "no credentials", "401"}},
		{"authorization", []string{"403", "forbidden", "permission denied"}},
		{"quota", []string{"429", "rate limit", "quota", "insufficient credit"}},
		{"model-unavailable", []string{"model not found", "no model", "unknown model", "unsupported model", "invalid model"}},
		{"invalid-native-options", []string{"unknown option", "invalid option", "unexpected argument", "invalid argument"}},
		{"timeout", []string{"timeout", "timed out", "deadline exceeded"}},
		{"network", []string{"connection refused", "network", "tls handshake", "fetch failed", "econnreset", "dns"}},
		{"native-eof", []string{"eof", "exited", "closed"}},
	} {
		for _, n := range p.needles {
			if strings.Contains(msg, n) {
				return p.label
			}
		}
	}
	return "unclassified"
}

func usageLabel(e turnEvidence) string {
	if e.input == 0 && e.output == 0 && e.cache == 0 {
		return "not reported"
	}
	return fmt.Sprintf("input=%d output=%d cache=%d", e.input, e.output, e.cache)
}
func runTurn(ctx context.Context, s interactive.AgentSession, prompt, marker string) (turnEvidence, error) {
	started := time.Now()
	var evidence turnEvidence
	// Send may involve a native RPC; session lifetime is independently bounded.
	if err := s.Send(prompt, "", nil, nil); err != nil {
		return evidence, fmt.Errorf("send failed (%s)", classify(err))
	}
	var text strings.Builder
	for {
		select {
		case <-ctx.Done():
			return evidence, ctx.Err()
		case e, ok := <-s.Events():
			if !ok {
				return evidence, errors.New("event stream ended without successful result")
			}
			evidence.events++
			switch e.Type {
			case interactive.EventPermissionRequest:
				// This probe never authorizes tool execution.
				if err := s.RespondPermission(e.RequestID, interactive.PermissionResult{Behavior: "deny", Message: "text-only acceptance probe"}); err != nil {
					return evidence, errors.New("permission denial failed")
				}
				return evidence, errors.New("unexpected permission request")
			case interactive.EventUserInputRequest:
				return evidence, errors.New("unexpected user input request")
			case interactive.EventToolUse:
				return evidence, errors.New("unexpected tool invocation")
			case interactive.EventError:
				// Do not log native error text: it can include provider configuration.
				return evidence, fmt.Errorf("native agent error (%s)", classify(e.Error))
			case interactive.EventText:
				if text.Len()+len(e.Content) > 1<<20 {
					return evidence, errors.New("response exceeds probe limit")
				}
				text.WriteString(e.Content)
			case interactive.EventResult:
				if !e.Done {
					continue
				}
				if e.Error != nil {
					return evidence, errors.New("terminal result reports error")
				}
				if strings.TrimSpace(text.String()) != marker && strings.TrimSpace(e.Content) != marker {
					return evidence, errors.New("exact marker missing from successful terminal response")
				}
				evidence.duration = time.Since(started)
				evidence.input = e.InputTokens
				evidence.output = e.OutputTokens
				evidence.cache = e.CacheReadInputTokens
				return evidence, nil
			}
		}
	}
}

// TestLiveSessions requires an explicit selection because these calls can
// consume paid inference. Run with the operator's authorized HOME and PATH.
// Each selected profile has to pass both a fresh turn and native resume.
func TestLiveSessions(t *testing.T) {
	selected := strings.TrimSpace(os.Getenv("GOAGENT_LIVE_AGENTS"))
	if selected == "" {
		t.Skip("set GOAGENT_LIVE_AGENTS to a comma-separated list of explicitly authorized profiles")
	}
	enabled := map[string]bool{}
	for _, name := range strings.Split(selected, ",") {
		enabled[strings.TrimSpace(name)] = true
	}
	for name := range enabled {
		found := false
		for _, p := range profiles {
			if p.name == name {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("unknown live acceptance profile %q", name)
		}
	}
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })
	registry := all.NewRegistry()
	for _, profile := range profiles {
		if !enabled[profile.name] {
			continue
		}
		t.Run(profile.name, func(t *testing.T) {
			t.Parallel()
			bin, err := exec.LookPath(profile.binary)
			if err != nil {
				t.Fatal("selected agent executable not available")
			}
			dir := t.TempDir()
			opts := map[string]any{"cmd": bin, "work_dir": dir, "cc_data_dir": filepath.Join(dir, "host-data")}
			for k, v := range profile.options {
				opts[k] = v
			}
			if model := os.Getenv("GOAGENT_LIVE_MODEL_" + strings.ToUpper(profile.name)); model != "" {
				opts["model"] = model
			}
			a, err := registry.Create(profile.name, opts)
			if err != nil {
				t.Fatalf("driver construction failed (%s)", classify(err))
			}
			defer a.Stop()
			ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
			defer cancel()
			s, err := a.StartSession(ctx, "")
			if err != nil {
				t.Fatalf("fresh session start failed (%s)", classify(err))
			}
			closed := false
			defer func() {
				if !closed {
					_ = s.Close()
				}
			}()
			var nonce [8]byte
			if _, err = rand.Read(nonce[:]); err != nil {
				t.Fatal(err)
			}
			marker := "GOAGENT_" + strings.ToUpper(hex.EncodeToString(nonce[:]))
			result, err := runTurn(ctx, s, "Text-only integration test. Do not use any tools, inspect files, or change anything. Remember this exact identifier for our next turn and reply with only the identifier: "+marker, marker)
			if err != nil {
				t.Fatalf("fresh: %v", err)
			}
			sid := s.CurrentSessionID()
			if strings.TrimSpace(sid) == "" {
				t.Fatal("fresh turn returned no native session ID")
			}
			t.Logf("fresh PASS elapsed=%s events=%d tokens(%s)", result.duration.Round(time.Millisecond), result.events, usageLabel(result))
			closed = true
			if err = s.Close(); err != nil {
				t.Fatal("close failed")
			}
			resumed, err := a.StartSession(ctx, sid)
			if err != nil {
				t.Fatalf("resume start failed (%s)", classify(err))
			}
			defer resumed.Close()
			result, err = runTurn(ctx, resumed, "Text-only integration test. Do not use any tools. Reply with only the exact identifier I asked you to remember in the previous turn.", marker)
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if resumed.CurrentSessionID() != sid {
				t.Fatal("native session identity changed during resume")
			}
			t.Logf("resume PASS elapsed=%s events=%d tokens(%s)", result.duration.Round(time.Millisecond), result.events, usageLabel(result))
			fmt.Println("LIVE_ACCEPTANCE_PASS", profile.name)
		})
	}
}
