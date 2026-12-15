// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors

// Package filelock provides process ownership that is released on process exit.
package filelock

import "errors"

// ErrLocked means another process already owns the resource.
var ErrLocked = errors.New("resource is already locked")
