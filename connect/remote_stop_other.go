// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
//go:build !linux && !darwin && !windows

package connect

import (
	"errors"
	"os/exec"
)

func StopRemoteCommand(*exec.Cmd) error {
	return errors.New("remote process-tree supervision requires Linux or macOS")
}
