// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package eksauth

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// promptSignals end the MFA prompt with the terminal restored: ^C, Ctrl-\
// (SIGQUIT, which would otherwise dump goroutines over a silent terminal),
// SIGTERM and SIGHUP (the terminal went away).
var promptSignals = []os.Signal{os.Interrupt, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP}

// disableEcho turns terminal echo off on f and returns a function that
// restores the previous settings. ok is false when f is not a terminal.
//
// Only ECHO is cleared; the line discipline stays canonical with signals
// on, so a line is read with a plain read(2): Enter ends it, ^D on an
// empty line is a 0-byte read (io.EOF) and ^C raises SIGINT.
// (term.ReadPassword loops on a 0-byte read and so ignores ^D.)
func disableEcho(f *os.File) (restore func(), ok bool) {
	fd := int(f.Fd()) //nolint:gosec // fd fits int
	old, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		return func() {}, false
	}
	st := *old
	st.Lflag &^= unix.ECHO
	st.Lflag |= unix.ICANON | unix.ISIG
	st.Iflag |= unix.ICRNL
	if err := unix.IoctlSetTermios(fd, ioctlSetTermios, &st); err != nil {
		return func() {}, false
	}
	return func() { _ = unix.IoctlSetTermios(fd, ioctlSetTermios, old) }, true
}
