// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package tui

import "golang.org/x/sys/unix"

// ioctl requests for termios (ioctlSetTermios is used by the tests).
const (
	ioctlGetTermios = unix.TIOCGETA
	ioctlSetTermios = unix.TIOCSETA
)
