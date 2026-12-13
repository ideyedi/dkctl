// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build !windows

package tui

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// openTTY opens the controlling terminal the way tcell does (/dev/tty).
// It is replaceable in tests.
var openTTY = func() (*os.File, error) {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if !term.IsTerminal(int(f.Fd())) {
		_ = f.Close()
		return nil, errors.New("/dev/tty is not a terminal")
	}
	return f, nil
}

// exitFunc is os.Exit, replaceable in tests.
var exitFunc = os.Exit

// rawPollInterval is how often guardTerminal checks whether k9s has put
// the terminal into raw mode.
var rawPollInterval = 100 * time.Millisecond

// resetSeq leaves the alternate screen, shows the cursor and turns off the
// mouse reporting modes tcell enables.
const resetSeq = "\x1b[?1049l\x1b[?25h\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l"

// guardTerminal restores tty (termios, alternate screen, cursor, mouse
// modes), runs cleanup (if not nil) and exits with 128+signal when dkctl
// tui receives SIGTERM, SIGHUP or an external SIGINT while k9s owns the
// terminal. tcell only restores the terminal on a normal shutdown.
//
// SIGHUP is not reliably covered: k9s's own SIGHUP handler calls
// os.Exit(0) at the same time and usually wins, leaving the alternate
// screen and a hidden cursor. That needs the fork patch listed in
// docs/k9s-fork.md.
//
// SIGINT: k9s runs logs, shells, editors and plugins (less, watch, top)
// in dkctl's foreground process group, so a keyboard Ctrl-C meant for
// them reaches dkctl too, and k9s handles it (it cancels the command).
// The terminal driver only raises SIGINT from the keyboard while ISIG is
// set. tcell's raw mode clears ISIG, so once k9s has switched to raw
// mode, a SIGINT is dkctl's to handle only while ISIG is still clear
// (k9s owns the screen and the signal came from outside, e.g. kill -INT).
// With ISIG set again, a foreground command or k9s's suspended screen has
// the terminal and the SIGINT is left to them. Before k9s switches to raw
// mode, a SIGINT (Ctrl-C while k9s starts) exits as usual.
//
// The returned function stops the guard.
func guardTerminal(tty *os.File, cleanup func()) func() {
	if tty == nil {
		return func() {}
	}
	fd := int(tty.Fd())
	saved, err := term.GetState(fd)
	if err != nil {
		return func() {}
	}

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	done := make(chan struct{})
	var seenRaw atomic.Bool
	poll, exit := rawPollInterval, exitFunc

	go func() {
		t := time.NewTicker(poll)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if on, err := keyboardSignals(fd); err == nil && !on {
					seenRaw.Store(true)
					return
				}
			}
		}
	}()

	go func() {
		for {
			select {
			case <-done:
				return
			case s := <-sigs:
				if s == syscall.SIGINT && seenRaw.Load() {
					// An unreadable state counts as "keyboard": the
					// foreground command keeps its Ctrl-C.
					if on, err := keyboardSignals(fd); err != nil || on {
						continue
					}
				}
				_ = term.Restore(fd, saved)
				_, _ = tty.WriteString(resetSeq)
				if cleanup != nil {
					cleanup()
				}
				code := 1
				if n, ok := s.(syscall.Signal); ok {
					code = 128 + int(n)
				}
				exit(code)
			}
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			signal.Stop(sigs)
			close(done)
		})
	}
}

// keyboardSignals reports whether the terminal raises signals from keys
// (ISIG), i.e. whether a Ctrl-C typed now becomes a SIGINT.
func keyboardSignals(fd int) (bool, error) {
	t, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		return false, err
	}
	return t.Lflag&unix.ISIG != 0, nil
}

// checkTERM rejects a TERM that tcell cannot drive (no cursor addressing):
// k9s would fail with an English error and its whole usage text.
func checkTERM() error {
	switch t := os.Getenv("TERM"); t {
	case "":
		return errors.New("TERM이 설정되지 않아 dkctl tui를 실행할 수 없습니다. TERM=xterm-256color 등으로 설정하세요")
	case "dumb":
		return fmt.Errorf("TERM=%s 터미널에서는 dkctl tui를 실행할 수 없습니다. TERM=xterm-256color 등으로 설정하세요", t)
	}
	return nil
}

// privateUmask makes the files and directories k9s and client-go create
// while dkctl tui runs private (0700/0600, spec 5.5.1). It returns a
// function that restores the previous umask.
func privateUmask() func() {
	old := syscall.Umask(0o077)
	return func() { syscall.Umask(old) }
}
