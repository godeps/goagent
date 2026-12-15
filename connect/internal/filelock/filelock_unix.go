// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors

//go:build !windows

package filelock

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
)

// Acquire takes a nonblocking exclusive lock. Keep the returned handle open
// for the resource's lifetime; the lock file itself must never be removed.
func Acquire(path string) (io.Closer, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w: %s", ErrLocked, path)
		}
		return nil, err
	}
	return &ownedLock{file: file}, nil
}

// Explicitly unlock before close: a concurrently forked child can temporarily
// retain a close-on-exec duplicate until it execs. Close alone delays release.
type ownedLock struct {
	file *os.File
	once sync.Once
	err  error
}

func (l *ownedLock) Close() error {
	l.once.Do(func() { l.err = errors.Join(syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN), l.file.Close()) })
	return l.err
}
