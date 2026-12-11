package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	core "github.com/godeps/goagent/driver/interactive/support"
)

// These integration tests use real provider credentials from ~/.cc-connect/config.toml.
// They verify that provider switching correctly sets up env vars and that agent
// sessions can be started with the right configuration.
//
// Run with: CC_RUN_PROVIDER_INTEGRATION=1 go test ./agent/claudecode -run TestIntegration -v
// Skip explicitly with: CC_SKIP_INTEGRATION=1

type providerFixture struct {
	Name      string
	WorkDir   string
	CodexHome string
	Providers []core.ProviderConfig
}

func skipIfNoConfig(t *testing.T) *providerFixture {
	t.Helper()
	if os.Getenv("CC_SKIP_INTEGRATION") == "1" || os.Getenv("CC_RUN_PROVIDER_INTEGRATION") != "1" {
		t.Skip("set CC_RUN_PROVIDER_INTEGRATION=1 and GOAGENT_PROVIDER_FIXTURE to run the explicit provider integration fixture")
	}
	path := os.Getenv("GOAGENT_PROVIDER_FIXTURE")
	if path == "" {
		t.Skip("no explicit GOAGENT_PROVIDER_FIXTURE")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal("cannot open provider fixture")
	}
	defer f.Close()
	var fixture providerFixture
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(&fixture); err != nil {
		t.Fatal("invalid provider fixture")
	}
	return &fixture
}

func findProjectProviders(fixture *providerFixture, agentType string) (string, []core.ProviderConfig, string) {
	return fixture.Name, fixture.Providers, fixture.WorkDir
}

func TestIntegration_ProviderSwitch_EnvVars(t *testing.T) {
	cfg := skipIfNoConfig(t)

	name, providers, _ := findProjectProviders(cfg, "claudecode")
	if name == "" {
		t.Skip("no claudecode project with providers found")
	}
	if len(providers) < 2 {
		t.Skipf("project %q has only %d provider(s), need at least 2", name, len(providers))
	}

	a := &Agent{
		providers: providers,
		activeIdx: -1,
	}

	p0, p1 := providers[0], providers[1]
	t.Logf("provider[0]: name=%s model=%s base_url=%s", p0.Name, p0.Model, p0.BaseURL)
	t.Logf("provider[1]: name=%s model=%s base_url=%s", p1.Name, p1.Model, p1.BaseURL)

	a.SetActiveProvider(p0.Name)
	env0 := envSliceToMap(a.providerEnvLocked())

	if p0.BaseURL != "" {
		if got := env0["ANTHROPIC_BASE_URL"]; got != p0.BaseURL {
			t.Errorf("provider[0] ANTHROPIC_BASE_URL = %q, want %q", got, p0.BaseURL)
		}
	}
	if p0.Model != "" {
		if got := env0["ANTHROPIC_MODEL"]; got != p0.Model {
			t.Errorf("provider[0] ANTHROPIC_MODEL = %q, want %q", got, p0.Model)
		}
	}

	a.SetActiveProvider(p1.Name)
	env1 := envSliceToMap(a.providerEnvLocked())

	if p1.BaseURL != "" {
		if got := env1["ANTHROPIC_BASE_URL"]; got != p1.BaseURL {
			t.Errorf("provider[1] ANTHROPIC_BASE_URL = %q, want %q", got, p1.BaseURL)
		}
	}
	if p1.Model != "" {
		if got := env1["ANTHROPIC_MODEL"]; got != p1.Model {
			t.Errorf("provider[1] ANTHROPIC_MODEL = %q, want %q", got, p1.Model)
		}
	}

	if p0.BaseURL != p1.BaseURL {
		if env0["ANTHROPIC_BASE_URL"] == env1["ANTHROPIC_BASE_URL"] {
			t.Error("providers have different base_urls but env didn't change after switch")
		}
	}
	if p0.Model != p1.Model && p0.Model != "" && p1.Model != "" {
		if env0["ANTHROPIC_MODEL"] == env1["ANTHROPIC_MODEL"] {
			t.Error("providers have different models but ANTHROPIC_MODEL didn't change after switch")
		}
	}
}

func TestIntegration_ProviderSwitch_SessionStartModel(t *testing.T) {
	cfg := skipIfNoConfig(t)

	name, providers, workDir := findProjectProviders(cfg, "claudecode")
	if name == "" {
		t.Skip("no claudecode project with providers found")
	}
	if len(providers) < 2 {
		t.Skipf("project %q has only %d provider(s), need at least 2", name, len(providers))
	}
	if workDir == "" {
		workDir = "/tmp"
	}

	cliBin, err := exec.LookPath("claude")
	if err != nil {
		t.Skipf("claude CLI not found: %v", err)
	}

	for _, prov := range providers[:2] {
		t.Run(prov.Name, func(t *testing.T) {
			a := &Agent{
				model:     "default-model",
				providers: providers,
				activeIdx: -1,
				workDir:   workDir,
				cmd:       cliBin,
			}
			a.SetActiveProvider(prov.Name)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			sess, err := a.StartSession(ctx, "")
			if err != nil {
				t.Fatalf("StartSession failed: %v", err)
			}
			defer sess.Close()

			cs := sess.(*claudeSession)
			envMap := envSliceToMap(cs.cmd.Env)

			if prov.Model != "" {
				found := false
				for _, arg := range cs.cmd.Args {
					if arg == prov.Model {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("--model %q not found in args: %v", prov.Model, cs.cmd.Args)
				}
			}

			if prov.BaseURL != "" {
				gotURL := envMap["ANTHROPIC_BASE_URL"]
				if gotURL == "" {
					t.Error("ANTHROPIC_BASE_URL not set in session env")
				} else if !strings.Contains(gotURL, "127.0.0.1") && gotURL != prov.BaseURL {
					t.Errorf("ANTHROPIC_BASE_URL = %q, want %q (or proxy URL)", gotURL, prov.BaseURL)
				}
			}

			if prov.Model != "" {
				if got := envMap["ANTHROPIC_MODEL"]; got != prov.Model {
					t.Errorf("ANTHROPIC_MODEL = %q, want %q", got, prov.Model)
				}
			}

			t.Logf("session started OK: pid=%d, model=%s, env_model=%s, env_base_url=%s",
				cs.cmd.Process.Pid,
				prov.Model,
				envMap["ANTHROPIC_MODEL"],
				envMap["ANTHROPIC_BASE_URL"])
		})
	}
}
