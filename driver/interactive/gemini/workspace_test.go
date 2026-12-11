package gemini

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"testing"
	"time"

	core "github.com/godeps/goagent/driver/interactive/support"
)

type workspaceProcessReport struct {
	Executable  string
	Args        []string
	WorkDir     string
	ConfigEnv   string
	ProviderEnv string
	SessionEnv  string
	Prompt      string
}

func TestGeminiWorkspaceProcess(t *testing.T) {
	if os.Getenv("CC_GEMINI_WORKSPACE_HELPER") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		os.Exit(20)
	}
	executable, err := os.Executable()
	if err != nil {
		os.Exit(24)
	}
	cwd, err := os.Getwd()
	if err != nil {
		os.Exit(21)
	}
	prompt, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(22)
	}
	report, err := json.Marshal(workspaceProcessReport{
		Executable: executable, Args: args[1:], WorkDir: cwd, ConfigEnv: os.Getenv("CC_GEMINI_CONFIG"),
		ProviderEnv: os.Getenv("CC_GEMINI_PROVIDER"), SessionEnv: os.Getenv("CC_GEMINI_OLD_SESSION"), Prompt: string(prompt),
	})
	if err != nil {
		os.Exit(23)
	}
	fmt.Println(`{"type":"init","session_id":"synthetic-workspace-session"}`)
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "message", "role": "assistant", "content": "WORKSPACE_REPORT:" + string(report)})
	fmt.Println(`{"type":"result","status":"success"}`)
	os.Exit(0)
}

func workspaceSnapshot(t *testing.T, agent core.Agent) map[string]any {
	t.Helper()
	snapshotter, ok := agent.(core.WorkspaceAgentOptionSnapshotter)
	if !ok {
		t.Fatal("Gemini must preserve constructor options when creating workspace agents")
	}
	return snapshotter.WorkspaceAgentOptions()
}

func TestWorkspaceAgentOptions_RoundTripAndIsolation(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		timeout any
		want    time.Duration
	}{
		{"omitted", nil, 0}, {"zero", 0, 0}, {"negative", int64(-1), 0},
		{"int", 7, 7 * time.Minute}, {"int64", int64(3), 3 * time.Minute}, {"float64", float64(2), 2 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := []string{bin, "prefix with spaces", `quote"and\backslash`, "--flag=value"}
			original, err := New(map[string]any{
				"cmd": command, "work_dir": t.TempDir(), "timeout_mins": tc.timeout,
				"env": map[string]any{"KEY": "value=with spaces", "EMPTY": ""},
			})
			if err != nil {
				t.Fatal(err)
			}
			base := original.(*Agent)
			base.SetModel("current-model")
			base.SetMode("edit")
			base.SetProviders([]core.ProviderConfig{{Name: "fixture", APIKey: "synthetic-provider-key", Model: "provider-model"}})
			base.SetActiveProvider("fixture")
			base.SetSessionEnv([]string{"SESSION_ONLY=synthetic-session"})
			opts := workspaceSnapshot(t, original)
			if _, ok := opts["work_dir"]; ok {
				t.Error("snapshot must omit work_dir")
			}
			if got := opts["model"]; got != "current-model" {
				t.Errorf("model = %v, want current-model", got)
			}
			if got := opts["mode"]; got != "auto_edit" {
				t.Errorf("mode = %v, want auto_edit", got)
			}
			if got := opts["timeout_mins"]; got != int64(tc.want/time.Minute) {
				t.Errorf("timeout_mins = %#v", got)
			}
			env, ok := opts["env"].(map[string]string)
			if !ok || !reflect.DeepEqual(env, map[string]string{"KEY": "value=with spaces", "EMPTY": ""}) {
				t.Fatalf("config env snapshot = %#v", opts["env"])
			}
			opts["work_dir"] = t.TempDir()
			recreated, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			clone := recreated.(*Agent)
			if clone.timeout != tc.want {
				t.Errorf("recreated timeout = %v, want %v", clone.timeout, tc.want)
			}
			if clone.GetModel() != "current-model" {
				t.Errorf("provider model leaked into base model: %q", clone.GetModel())
			}
			if len(clone.providers) != 0 || len(clone.sessionEnv) != 0 {
				t.Error("provider/session state must be wired separately")
			}
			clone.SetProviders(base.ListProviders())
			clone.SetActiveProvider("fixture")
			if clone.GetModel() != "provider-model" {
				t.Errorf("active provider model = %q", clone.GetModel())
			}
			clone.SetActiveProvider("")
			if clone.GetModel() != "current-model" {
				t.Errorf("clearing provider lost base model: %q", clone.GetModel())
			}
			session, err := clone.StartSession(context.Background(), "")
			if err != nil {
				t.Fatal(err)
			}
			if session.(*geminiSession).timeout != tc.want {
				t.Errorf("session timeout = %v, want %v", session.(*geminiSession).timeout, tc.want)
			}
			if err := session.Close(); err != nil {
				t.Fatal(err)
			}
			// Neither a caller nor a recreated agent may mutate the original snapshot source.
			opts["cmd"].([]string)[1] = "mutated-prefix"
			env["KEY"] = "mutated-env"
			clone.cliExtraArgs[1] = "mutated-clone"
			clone.configEnv[0] = "KEY=mutated-clone"
			fresh := workspaceSnapshot(t, original)
			if !reflect.DeepEqual(fresh["cmd"], command) {
				t.Errorf("command snapshot aliases source: %#v", fresh["cmd"])
			}
			if !reflect.DeepEqual(fresh["env"], map[string]string{"KEY": "value=with spaces", "EMPTY": ""}) {
				t.Errorf("env snapshot aliases source: %#v", fresh["env"])
			}
		})
	}
}

func TestWorkspaceAgentOptions_Defaults(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(map[string]any{"cmd": bin})
	if err != nil {
		t.Fatal(err)
	}
	opts := workspaceSnapshot(t, a)
	if _, ok := opts["env"]; ok {
		t.Errorf("empty config env should be omitted: %#v", opts["env"])
	}
	if opts["model"] != "" || opts["mode"] != "default" || opts["timeout_mins"] != int64(0) {
		t.Errorf("defaults changed: %#v", opts)
	}
	recreated, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if recreated.(*Agent).timeout != 0 {
		t.Error("disabled timeout was not preserved")
	}
}

func TestWorkspaceAgentOptions_ConcurrentChanges(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(map[string]any{"cmd": []string{bin, "prefix"}, "env": map[string]string{"KEY": "value"}})
	if err != nil {
		t.Fatal(err)
	}
	snapshotter, ok := a.(core.WorkspaceAgentOptionSnapshotter)
	if !ok {
		t.Fatal("Gemini must implement WorkspaceAgentOptionSnapshotter")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			a.(*Agent).SetModel("current-model")
			a.(*Agent).SetMode("plan")
		}
	}()
	for range 50 {
		opts := snapshotter.WorkspaceAgentOptions()
		opts["cmd"].([]string)[0] = "mutation"
		opts["env"].(map[string]string)["KEY"] = "mutation"
	}
	<-done
	if got := snapshotter.WorkspaceAgentOptions()["cmd"].([]string)[0]; got != bin {
		t.Fatalf("concurrent snapshot changed command to %q", got)
	}
}
