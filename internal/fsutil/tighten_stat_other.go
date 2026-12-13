// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build !(darwin || ios || freebsd || netbsd || linux || android || openbsd || dragonfly || solaris || illumos)

package fsutil

import "io/fs"

// dirStat cannot read the inode and status-change time here, so
// TightenTreeStamped records nothing and always walks the whole tree.
func dirStat(fs.FileInfo) (dirRecord, bool) { return dirRecord{}, false }
