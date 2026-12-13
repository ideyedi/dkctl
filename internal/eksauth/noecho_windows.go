// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build windows

package eksauth

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// promptSignals end the MFA prompt with the console mode restored: Ctrl-C
// and Ctrl-Break (os.Interrupt) and closing the console (SIGTERM).
var promptSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

// disableEcho turns console echo off on f and returns a function that
// restores the previous mode. ok is false when f is not a console.
//
// Line input stays on, so Enter ends the line, Ctrl-Z then Enter is EOF
// and Ctrl-C raises os.Interrupt.
func disableEcho(f *os.File) (restore func(), ok bool) {
	h := windows.Handle(f.Fd())
	var old uint32
	if err := windows.GetConsoleMode(h, &old); err != nil {
		return func() {}, false
	}
	mode := old&^windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT
	if err := windows.SetConsoleMode(h, mode); err != nil {
		return func() {}, false
	}
	return func() { _ = windows.SetConsoleMode(h, old) }, true
}
