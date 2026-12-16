package connect

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/godeps/goagent/runner"
	wire "github.com/godeps/goim/remote"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestTransferRetriesOnlyOriginalBlob(t *testing.T) {
	var puts, starts atomic.Int32
	st, _, _, _ := setup(t)
	creds := st.Snapshot().Profile.Credentials
	input := []byte("input")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var x transfer
		if r.URL.Path != "/api/agents/v1/device/files" || r.Header.Get("Authorization") != "Bearer "+creds.Token || json.NewDecoder(r.Body).Decode(&x) != nil || x.AttemptID != "attempt" || x.RunID != "run" || x.Fence != 4 {
			t.Error("binding")
			w.WriteHeader(403)
			return
		}
		enc := json.NewEncoder(w)
		switch x.Kind {
		case "plan":
			_ = enc.Encode(plan{Isolated: true, Inputs: []fileSpec{{"docs/in", digestFile(input)}}, Outputs: []string{"out"}})
		case "get":
			_ = enc.Encode(transfer{Name: "docs/in", Digest: digestFile(input), Data: input})
		case "put":
			if x.Name != "out" || string(x.Data) != "output" || x.Digest != digestFile(x.Data) {
				t.Error("bad retry payload")
			}
			if puts.Add(1) == 1 {
				w.WriteHeader(503)
				return
			}
			_ = enc.Encode(true)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	link := &Link{profile: Profile{Paired: true, BaseURL: server.URL + "/api/agents/v1", Credentials: creds}, insecure: true}
	exec := executeFunc(func(ctx context.Context, r runner.Request, _ runner.Emitter, _ runner.Approver) (runner.Result, error) {
		starts.Add(1)
		data, e := os.ReadFile(filepath.Join(r.CWD, "docs", "in"))
		if r.CWD == dir || e != nil || string(data) != "input" {
			t.Fatal("input integrity", e)
		}
		if e = os.WriteFile(filepath.Join(r.CWD, "out"), []byte("output"), 0600); e != nil {
			t.Fatal(e)
		}
		return runner.Result{State: wire.EventCompleted, Stopped: true}, nil
	})
	device := Runtime{Link: link, Executor: exec}
	res, e := device.runWithFiles(context.Background(), wire.Run{AttemptID: "attempt", ID: "run", Fence: 4}, runner.Request{CWD: dir}, nil, nil)
	if e != nil || res.State != wire.EventCompleted || starts.Load() != 1 || puts.Load() != 2 {
		t.Fatal(res.State, e, starts.Load(), puts.Load())
	}
}
func TestTransferDisallowsLinksTraversalAndOversize(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0600)
	if e := os.Link(filepath.Join(dir, "file"), filepath.Join(dir, "hard")); e != nil {
		t.Fatal(e)
	}
	names := []string{"../escape", "secret/../../file", ".git/config", "/tmp/other", "hard", "big"}
	if e := os.Symlink("file", filepath.Join(dir, "sym")); e == nil {
		names = append(names, "sym")
	} else if runtime.GOOS != "windows" {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "big"), make([]byte, maxFile+1), 0600); e != nil {
		t.Fatal(e)
	}
	for _, name := range names {
		if e := (&Link{}).upload(context.Background(), dir, transfer{}, []string{name}); !errors.Is(e, errManifest) {
			t.Errorf("%s: %v", name, e)
		}
	}
}
func TestDeviceLocalConsentAndCustomManifest(t *testing.T) {
	st, e := Open(t.TempDir(), "https://example.invalid/api/agents/v1", "operator")
	if e != nil {
		t.Fatal(e)
	}
	if e = st.Register(context.Background(), Registration{Code: func() (string, error) { t.Fatal("code read before consent"); return "", nil }}); e == nil {
		t.Fatal("consent required")
	}
	_, _, svc, _ := setup(t)
	code, e := svc.CreatePairing(context.Background(), wire.Principal{ID: "operator"}, wire.PairingRequest{Name: "test"})
	if e != nil {
		t.Fatal(e)
	}
	if e = st.ConfigureManifest(code.Code, "host", []wire.Agent{{Name: "embedded", Capabilities: []string{"share"}}}, map[string]string{"dev": t.TempDir()}); e != nil {
		t.Fatal(e)
	}
	if _, e = nativeExecutor(st.Snapshot().Profile.Agents); e == nil {
		t.Fatal("custom driver must not execute as a local CLI")
	}
}
