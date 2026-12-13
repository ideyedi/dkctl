// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build !unix

package fsutil

import "io/fs"

// chmodNoFollow is not used outside Unix (TightenTree returns early on
// Windows, where modes do not reflect ACLs).
func chmodNoFollow(string, bool, fs.FileMode) error { return nil }
