// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build windows

package eksauth

import "os"

// fileSecure on Windows only rejects non-regular files (symlinks,
// reparse points): Go's FileMode does not reflect ACLs, so the cache
// contents are protected with DPAPI instead.
func fileSecure(fi os.FileInfo) bool { return fi.Mode().IsRegular() }

// dirSecure relies on the user profile directory ACLs on Windows.
func dirSecure(dir string) error {
	_, err := os.Stat(dir)
	return err
}
