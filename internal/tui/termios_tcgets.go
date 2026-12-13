// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build aix || linux || solaris

package tui

import "golang.org/x/sys/unix"

// ioctl requests for termios (ioctlSetTermios is used by the tests).
const (
	ioctlGetTermios = unix.TCGETS
	ioctlSetTermios = unix.TCSETS
)
