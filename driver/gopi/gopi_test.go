package gopi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type access struct {
	calls atomic.Int32
	err   error
}

func (a *access) List(context.Context) ([]Tool, error) {
	return []Tool{{Name: "save", InputSchema: json.RawMessage(`{"type":"object"}`)}}, nil
}
func (a *access) Call(context.Context, string, json.RawMessage) (string, error) {
	a.calls.Add(1)
	return "receipt", a.err
}
func TestRunLocalUsesNativeCheckpointAndGrants(t *testing.T) {
	for _, tc := range []struct {
		name, tool, args string
		fail             bool
		wantCalls        int32
	}{
		{"allow", "save", "{}", false, 1}, {"invented", "ungranted", "{}", false, 0}, {"malformed", "save", "[]", false, 0}, {"uncertain", "save", "{}", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if calls.Add(1) == 1 {
					fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"one","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`, tc.tool, tc.args)
					return
				}
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"finished"},"finish_reason":"stop"}]}`)
			}))
			defer srv.Close()
			a := &access{}
			if tc.fail {
				a.err = errors.New("lost receipt")
			}
			r, err := New(Config{Model: ModelConfig{Name: "fixture", BaseURL: srv.URL, API: OpenAI}})
			if err != nil {
				t.Fatal(err)
			}
			out, err := RunLocal(t.Context(), r, TextRequest("", "prompt", nil), a)
			if tc.fail {
				if !errors.Is(err, ErrUnknown) || calls.Load() != 1 {
					t.Fatalf("unknown outcome %q %v model=%d", out, err, calls.Load())
				}
			} else if err != nil || out != "finished" || calls.Load() != 2 {
				t.Fatalf("result %q %v models=%d", out, err, calls.Load())
			}
			if a.calls.Load() != tc.wantCalls {
				t.Fatalf("tool calls=%d want=%d", a.calls.Load(), tc.wantCalls)
			}
		})
	}
}
