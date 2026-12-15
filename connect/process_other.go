// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
//go:build !linux && !darwin

package connect

import (
	"os"
	"os/exec"
)

// CheckPlatform rejects native execution on unsupported systems.
func prepareCommand(cmd *exec.Cmd) {}

func singleLink(os.FileInfo) bool { return false }
