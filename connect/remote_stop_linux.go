// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors
//go:build linux

package connect

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Linux can retain a killed orphan as a zombie until its new parent reaps it.
// Such a member cannot execute; distinguish it from a live child rather than
// confusing kill(pgid,0) success with running work.
func remoteGroupStopped(pgid int) (bool, error) {
	if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	matched := false
	for _, entry := range entries {
		if _, err = strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, e := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return false, e
		}
		end := strings.LastIndexByte(string(data), ')')
		if end < 0 {
			return false, errors.New("invalid process status")
		}
		fields := strings.Fields(string(data[end+1:]))
		if len(fields) < 3 {
			return false, errors.New("short process status")
		}
		group, e := strconv.Atoi(fields[2])
		if e != nil {
			return false, e
		}
		if group != pgid {
			continue
		}
		matched = true
		if fields[0] != "Z" && fields[0] != "X" {
			return false, nil
		}
	}
	if matched {
		return true, nil
	}
	// A group that appears during the scan is not claimed to be stopped.
	return errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH), nil
}
