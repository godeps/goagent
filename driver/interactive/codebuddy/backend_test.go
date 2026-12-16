package codebuddy

import (
	sharedacp "github.com/godeps/goagent/driver/interactive/acp"
	"os"
	"testing"
)

func TestBackendDefaultACPAndExplicitNative(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	opts := map[string]any{"cmd": path, "work_dir": t.TempDir(), "env": map[string]string{}}
	a, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.(*sharedacp.Agent); !ok || a.Name() != "codebuddy" {
		t.Fatal("default backend is not named CodeBuddy ACP")
	}
	opts["backend"] = "native"
	a, err = New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.(*Agent); !ok {
		t.Fatal("native backend unavailable")
	}
	opts["backend"] = "invalid"
	if _, err = New(opts); err == nil {
		t.Fatal("unknown backend accepted")
	}
}
