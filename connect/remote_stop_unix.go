// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
//go:build linux || darwin

package connect

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// StopRemoteCommand signals the owned process group and verifies that no
// runnable member remains. A parent exit alone is not cancellation evidence.
func StopRemoteCommand(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	pgid := cmd.Process.Pid
	if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		stopped, err := remoteGroupStopped(pgid)
		if err != nil {
			return err
		}
		if stopped {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("remote process group is not confirmed stopped")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
