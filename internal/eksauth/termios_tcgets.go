// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build aix || linux || solaris

package eksauth

import "golang.org/x/sys/unix"

const (
	ioctlGetTermios = unix.TCGETS
	ioctlSetTermios = unix.TCSETS
)
