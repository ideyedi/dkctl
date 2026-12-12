// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build dkctltest

package standard

import (
	"time"

	"github.com/ideyedi/dkctl/internal/home"
)

// SetApplyFuncForTest replaces the apply step used by Sync (6.2.6 failure
// injection) and returns a function restoring the previous one. Only in
// dkctltest builds.
func SetApplyFuncForTest(f func(home.Paths, ApplyOptions) (*ApplyResult, error)) (restore func()) {
	prev := applyFunc
	applyFunc = f
	return func() { applyFunc = prev }
}

// SetNowForTest replaces the clock used for state timestamps, .old-*
// names and recovery ages. Only in dkctltest builds.
func SetNowForTest(f func() time.Time) (restore func()) {
	prev := nowFunc
	nowFunc = f
	return func() { nowFunc = prev }
}
