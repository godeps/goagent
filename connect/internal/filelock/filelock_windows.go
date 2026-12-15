// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors

//go:build windows

package filelock

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"syscall"
)

type handleLock struct {
	handle syscall.Handle
	once   sync.Once
	err    error
}

func (l *handleLock) Close() error {
	l.once.Do(func() { l.err = syscall.CloseHandle(l.handle) })
	return l.err
}

// Acquire opens a persistent lock file without sharing its handle. Windows
// releases ownership automatically when the process exits.
func Acquire(path string) (io.Closer, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0,
		nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if errors.Is(err, syscall.Errno(32)) {
			return nil, fmt.Errorf("%w: %s", ErrLocked, path)
		}
		return nil, err
	}
	return &handleLock{handle: handle}, nil
}
