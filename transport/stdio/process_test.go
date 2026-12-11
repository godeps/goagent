package stdio

import (
	"fmt"
	"io"
	"os"
	"testing"
)

func TestEnvironmentPeer(t *testing.T) {
	if os.Getenv("GOAGENT_ENV_PEER") != "1" {
		return
	}
	fmt.Print(os.Getenv("GOAGENT_ENV_SECRET") + ":" + os.Getenv("GOAGENT_ENV_ALLOWED"))
	os.Exit(0)
}
func TestExplicitEnvironmentAndOutputAfterExit(t *testing.T) {
	t.Setenv("GOAGENT_ENV_SECRET", "must-not-inherit")
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(t.Context(), Options{Command: bin, Args: []string{"-test.run=^TestEnvironmentPeer$"}, Env: []string{"GOAGENT_ENV_PEER=1", "GOAGENT_ENV_ALLOWED=ok"}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err = p.Wait(); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(p.Output)
	if err != nil || string(data) != ":ok" {
		t.Fatalf("unexpected output: %q, %v", data, err)
	}
}
