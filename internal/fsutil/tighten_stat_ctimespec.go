// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build darwin || ios || freebsd || netbsd

package fsutil

import (
	"io/fs"
	"syscall"
)

// dirStat returns the identity of the directory fi for TightenTreeStamped:
// its times, inode and device. ok is false if they cannot be read.
func dirStat(fi fs.FileInfo) (r dirRecord, ok bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return dirRecord{}, false
	}
	return dirRecord{
		MTime: fi.ModTime().UnixNano(),
		CTime: st.Ctimespec.Nano(),
		Ino:   uint64(st.Ino),
		Dev:   uint64(st.Dev), //nolint:gosec // compared for equality only
	}, true
}
