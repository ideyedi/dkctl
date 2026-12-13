// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build windows

package eksauth

import (
	"os"

	"golang.org/x/sys/windows"
)

// ScreenOwnsTerminal reports whether f is a console that a full-screen
// program (k9s) currently drives: the console input has line input off,
// as a full-screen program sets it. A console in the normal line mode, as
// k9s leaves it while a command it started runs, and anything that is not
// a console report false.
func ScreenOwnsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	var mode uint32
	if err := windows.GetConsoleMode(windows.Handle(f.Fd()), &mode); err != nil {
		return false
	}
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer in.Close()
	if err := windows.GetConsoleMode(windows.Handle(in.Fd()), &mode); err != nil {
		return false
	}
	return mode&windows.ENABLE_LINE_INPUT == 0
}
