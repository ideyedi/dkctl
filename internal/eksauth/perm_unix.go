// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build !windows

package eksauth

import (
	"fmt"
	"os"
	"syscall"
)

// fileSecure reports whether a cache file may be trusted: a regular file
// (not a symlink), owned by the current uid, with no group/other access.
func fileSecure(fi os.FileInfo) bool {
	if !fi.Mode().IsRegular() {
		return false
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return int(st.Uid) == os.Getuid()
}

// dirSecure reports whether dir is owned by the current uid and not
// writable by group or other (spec 5.5.1).
func dirSecure(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s: 디렉터리가 아닙니다", dir)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: 소유자를 확인할 수 없습니다", dir)
	}
	if int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s: 현재 사용자 소유가 아닙니다", dir)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s: group/other 쓰기 권한이 있습니다(%#o)", dir, fi.Mode().Perm())
	}
	return nil
}
