//go:build windows

package connect

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godeps/goagent/connect/internal/platform"
	"golang.org/x/sys/windows"
)

func TestMain(m *testing.M) {
	if handled, c := RunJobChild(os.Args[1:]); handled {
		os.Exit(c)
	}
	if len(os.Args) > 2 && os.Args[1] == "__job_test_fixture" {
		switch os.Args[2] {
		case "parent":
			cmd := exec.Command(os.Args[0], "__job_test_fixture", "grandchild", os.Args[3])
			if cmd.Start() != nil {
				os.Exit(2)
			}
			os.Exit(0) // intentionally leave a live descendant in the job
		case "owner":
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "__job_test_fixture", "parent", os.Args[3])
			if PrepareRemoteCommand(cmd) != nil || cmd.Run() != nil {
				os.Exit(4)
			}
			until := time.Now().Add(10 * time.Second)
			for time.Now().Before(until) {
				if _, e := os.Stat(os.Args[4]); e == nil {
					os.Exit(0)
				}
				time.Sleep(20 * time.Millisecond)
			}
			os.Exit(5)
		case "grandchild":
			if os.WriteFile(os.Args[3], []byte(strconv.Itoa(os.Getpid())), 0600) != nil {
				os.Exit(3)
			}
			time.Sleep(30 * time.Second)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func TestWindowsJobReapsDescendantAfterParentExit(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "__job_test_fixture", "parent", pidFile)
	if err = PrepareRemoteCommand(cmd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = StopRemoteCommand(cmd) })
	if err = cmd.Run(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	var pid int
	for time.Now().Before(deadline) {
		b, e := os.ReadFile(pidFile)
		if e == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			if pid > 0 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("grandchild never started")
	}
	p, e := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if e != nil {
		t.Fatal(e)
	}
	defer windows.CloseHandle(p)
	if e = StopRemoteCommand(cmd); e != nil {
		t.Fatal(e)
	}
	event, e := windows.WaitForSingleObject(p, 2000)
	if e != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("grandchild still alive: %v %v", event, e)
	}
	if e = StopRemoteCommand(cmd); e != nil {
		t.Fatal(e)
	}
}
func TestWindowsJobRejectsBatchShellSyntax(t *testing.T) {
	_, _, err := windowsCommand(filepath.Join(t.TempDir(), "codebuddy.cmd"), []string{"--acp", "x&echo bad"})
	if err == nil {
		t.Fatal("untrusted batch syntax accepted")
	}
	cmd := exec.CommandContext(t.Context(), filepath.Join(t.TempDir(), "missing.exe"))
	if err = PrepareRemoteCommand(cmd); err != nil {
		t.Fatal(err)
	}
	if cmd.Run() == nil {
		t.Fatal("missing executable succeeded")
	}
	if err = StopRemoteCommand(cmd); err != nil {
		t.Fatal(fmt.Errorf("stop: %w", err))
	}
}

func TestWindowsJobKillsDescendantOnOwnerExit(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pidFile, release := filepath.Join(dir, "pid"), filepath.Join(dir, "release")
	owner := exec.CommandContext(t.Context(), self, "__job_test_fixture", "owner", pidFile, release)
	if err = owner.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Process.Kill() })
	deadline := time.Now().Add(8 * time.Second)
	var pid int
	for time.Now().Before(deadline) {
		b, e := os.ReadFile(pidFile)
		if e == nil {
			pid, _ = strconv.Atoi(string(b))
			if pid > 0 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("descendant not created")
	}
	p, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(p)
	if err = os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err = owner.Wait(); err != nil {
		t.Fatal(err)
	}
	event, err := windows.WaitForSingleObject(p, 3000)
	if err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("owner exit left descendant: %v %v", event, err)
	}
}
func TestWindowsPrivateProfileRejectsSharedACL(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := platform.PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil || !platform.Private(path, info) {
		t.Fatal("private inherited file rejected", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if platform.Private(path, info) {
		t.Fatal("Everyone-read ACL accepted")
	}
}
