// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build windows

package tui

import (
	"errors"
	"os"

	"golang.org/x/term"
)

// openTTY opens the console input the way tcell does (CONIN$). It is
// replaceable in tests.
var openTTY = func() (*os.File, error) {
	f, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if !term.IsTerminal(int(f.Fd())) {
		_ = f.Close()
		return nil, errors.New("CONIN$ is not a console")
	}
	return f, nil
}

// guardTerminal is a no-op on Windows: tcell restores the console mode
// itself and Windows has no SIGTERM/SIGHUP.
func guardTerminal(*os.File, func()) func() { return func() {} }

// checkTERM accepts any TERM: tcell drives the Windows console through
// the console API, not terminfo.
func checkTERM() error { return nil }

// privateUmask is a no-op on Windows (no umask; the user profile ACL
// applies, spec 5.5.1).
func privateUmask() func() { return func() {} }
