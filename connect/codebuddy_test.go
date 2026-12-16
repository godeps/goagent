// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
package connect

import (
	"context"
	"github.com/godeps/goim/remote"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestCodeBuddyNativeManifest(t *testing.T) {
	s, err := Open(t.TempDir(), "https://kao.test/api/agents/v1", "account-a")
	if err != nil {
		t.Fatal(err)
	}
	fs, err := remote.NewFileStore(filepath.Join(t.TempDir(), "service"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := remote.NewService(fs, remote.Options{Namespace: "codebuddy-test"})
	if err != nil {
		t.Fatal(err)
	}
	pair, err := svc.CreatePairing(context.Background(), remote.Principal{ID: "account-a"}, remote.PairingRequest{Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	workspace := map[string]string{"repo": t.TempDir()}
	for _, agents := range [][]string{{"codebuddy", "codebuddy"}, {"unavailable"}} {
		if err := s.Configure(pair.Code, "test-device", agents, workspace); err == nil {
			t.Fatal("invalid agent selection was accepted")
		}
	}
	if err := s.Configure(pair.Code, "test-device", []string{"codebuddy"}, workspace); err != nil {
		t.Fatal(err)
	}
	profile := s.Snapshot().Profile
	want := []string{"stream", "resume", "approval", "cancel", "kao-files-v1"}
	if len(profile.Enrollment.Agents) != 1 || profile.Enrollment.Agents[0].Name != "codebuddy" || !reflect.DeepEqual(profile.Enrollment.Agents[0].Capabilities, want) {
		t.Fatal("incorrect CodeBuddy manifest")
	}
}

func TestCodeBuddyNativeExecutor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("native connection supervision requires Unix")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "codebuddy")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	e, err := nativeExecutor([]string{"codebuddy"})
	if err != nil || e.CodeBuddyPath != path {
		t.Fatal("CodeBuddy executable not selected", err)
	}
	if _, err := nativeExecutor([]string{"codex"}); err == nil {
		t.Fatal("missing CLI was substituted")
	}
}
