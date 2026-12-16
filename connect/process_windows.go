//go:build windows

package connect

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const jobChild = "__connect_job_child"
const jobPrefix = "Local\\GoAgentConnect-"

var openJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenJobObjectW")

// The trusted helper attaches itself before launching the actual CLI. Its own
// job handle is then closed, so parent death kills the entire assigned tree.
func prepareCommand(cmd *exec.Cmd) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	target, args, err := windowsCommand(cmd.Path, cmd.Args[1:])
	if err != nil {
		return err
	}
	name := jobPrefix + rand.Text()
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	job, err := windows.CreateJobObject(nil, n)
	if err != nil {
		return err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return err
	}
	cmd.Path = self
	cmd.Args = append([]string{self, jobChild, name, target}, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var once sync.Once
	var stopErr error
	cmd.Cancel = func() error {
		once.Do(func() { stopErr = stopJob(cmd, job) })
		return stopErr
	}
	return nil
}

type jobAccounting struct {
	TotalUserTime, TotalKernelTime, ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime int64
	TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses     uint32
}

func stopJob(cmd *exec.Cmd, job windows.Handle) error {
	defer windows.CloseHandle(job)
	if cmd.Process != nil {
		// Prevent a not-yet-attached helper from starting any new process.
		// On Windows Go releases the process handle after Wait, and Kill
		// then returns EINVAL (rather than ErrProcessDone). We never call
		// Process.Release: this status means our exec.Cmd already waited.
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.EINVAL) {
			return fmt.Errorf("terminate Windows helper: %w", err)
		}
	}
	if err := windows.TerminateJobObject(job, 1); err != nil {
		return fmt.Errorf("terminate Windows job: %w", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		var a jobAccounting
		if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&a)), uint32(unsafe.Sizeof(a)), nil); err != nil {
			return fmt.Errorf("query Windows job: %w", err)
		}
		if a.ActiveProcesses == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("Windows job still has active processes")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func StopRemoteCommand(cmd *exec.Cmd) error {
	if cmd == nil {
		return nil
	}
	if len(cmd.Args) < 4 || cmd.Args[1] != jobChild || cmd.Cancel == nil {
		return errors.New("Windows process was not supervised")
	}
	return cmd.Cancel()
}

// On Windows npm launchers are .cmd files. Never interpolate arbitrary shell
// syntax: use the original executable directly, or restrict batch arguments to
// quoted literal tokens and disable delayed expansion.
func windowsCommand(path string, args []string) (string, []string, error) {
	if !filepath.IsAbs(path) {
		return "", nil, errors.New("Windows agent executable must be absolute")
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat":
		for _, token := range append([]string{path}, args...) {
			if strings.ContainsAny(token, "&|<>^%!\"\r\n\x00") {
				return "", nil, errors.New("unsafe Windows batch launcher argument")
			}
		}
	}
	return path, args, nil
}

func RunJobChild(args []string) (bool, int) {
	if len(args) == 0 || args[0] != jobChild {
		return false, 0
	}
	if len(args) < 3 || !strings.HasPrefix(args[1], jobPrefix) {
		return true, 125
	}
	n, err := windows.UTF16PtrFromString(args[1])
	if err != nil {
		return true, 125
	}
	// JOB_OBJECT_ASSIGN_PROCESS = 1.
	h, _, callErr := openJob.Call(1, 0, uintptr(unsafe.Pointer(n)))
	if h == 0 {
		fmt.Fprintln(os.Stderr, "connect child: job unavailable:", callErr)
		return true, 125
	}
	job := windows.Handle(h)
	proc, err := windows.GetCurrentProcess()
	if err == nil {
		err = windows.AssignProcessToJobObject(job, proc)
	}
	closeErr := windows.CloseHandle(job)
	if err != nil || closeErr != nil {
		fmt.Fprintln(os.Stderr, "connect child: cannot join job")
		return true, 125
	}
	target, argv, err := windowsCommand(args[2], args[3:])
	if err != nil {
		return true, 125
	}
	cmd := exec.Command(target, argv...)
	switch strings.ToLower(filepath.Ext(target)) {
	case ".cmd", ".bat":
		sys, err := windows.GetSystemDirectory()
		if err != nil {
			return true, 125
		}
		shell := filepath.Join(sys, "cmd.exe")
		tokens := append([]string{target}, argv...)
		for i, s := range tokens {
			tokens[i] = "\"" + s + "\""
		}
		cmd = exec.Command(shell)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CmdLine: "\"" + shell + "\" /d /v:off /s /c \"" + strings.Join(tokens, " ") + "\""}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err = cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return true, exit.ExitCode()
		}
		return true, 125
	}
	return true, 0
}

func singleLink(f *os.File, _ os.FileInfo) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil && info.NumberOfLinks == 1 && info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}
