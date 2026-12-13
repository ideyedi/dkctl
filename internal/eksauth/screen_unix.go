// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package eksauth

import (
	"os"

	"golang.org/x/sys/unix"
)

// ScreenOwnsTerminal reports whether f is a terminal that a full-screen
// program (k9s) currently drives: its line discipline is not canonical
// (raw or cbreak mode). Text written to f then lands on that program's
// screen. A terminal in the normal line mode, as k9s leaves it while a
// command it started (kubectl edit/exec, a shell plugin) runs, and
// anything that is not a terminal report false.
func ScreenOwnsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	st, err := unix.IoctlGetTermios(int(f.Fd()), ioctlGetTermios) //nolint:gosec // fd fits int
	if err != nil {
		return false
	}
	return st.Lflag&unix.ICANON == 0
}
