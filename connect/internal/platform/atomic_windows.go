// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors

//go:build windows

package platform

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		from, err := windows.UTF16PtrFromString(tmpName)
		if err != nil {
			return err
		}
		to, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		if lastErr = windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); lastErr == nil {
			return nil
		}
		if !errors.Is(lastErr, os.ErrPermission) && !isSharingViolation(lastErr) {
			return lastErr
		}
		time.Sleep(time.Duration(20*(attempt+1)) * time.Millisecond)
	}
	return lastErr
}

func isSharingViolation(err error) bool {
	// Windows 共享冲突表现为 ERROR_SHARING_VIOLATION (32) / ERROR_ACCESS_DENIED (5)。
	msg := err.Error()
	return strings.Contains(strings.ToLower(msg), "being used by another process") ||
		strings.Contains(strings.ToLower(msg), "sharing violation") ||
		strings.Contains(strings.ToLower(msg), "access is denied")
}
