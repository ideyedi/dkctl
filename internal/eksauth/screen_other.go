// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build !(aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris || windows)

package eksauth

import "os"

// ScreenOwnsTerminal is not supported on this platform: f is treated as a
// normal output.
func ScreenOwnsTerminal(*os.File) bool { return false }
