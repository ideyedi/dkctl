// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build !(aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris || windows)

package eksauth

import "os"

// disableEcho is not supported on this platform; the input is read as is.
func disableEcho(*os.File) (restore func(), ok bool) { return func() {}, false }

// promptSignals end the MFA prompt.
var promptSignals = []os.Signal{os.Interrupt}
