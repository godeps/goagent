// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
//go:build darwin

package connect

import (
	"errors"
	"syscall"
)

func remoteGroupStopped(pgid int) (bool, error) {
	err := syscall.Kill(-pgid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, nil
}
