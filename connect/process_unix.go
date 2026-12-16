// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
//go:build linux || darwin

package connect

import (
	"os"
	"os/exec"
	"syscall"
)

// prepareCommand 把子进程放入独立进程组（Setpgid），并在 ctx 取消时用
// SIGKILL 杀整个进程组（负 PID）。这保证超时/取消能终止 CLI 派生的子孙
// 进程，而不只是顶层进程。与 workbench.memory_process_unix 同形。
func prepareCommand(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}

func singleLink(_ *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
