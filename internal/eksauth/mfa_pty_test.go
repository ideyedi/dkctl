// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package eksauth

import (
	"bytes"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// ptyPrompt runs prompter.Token with stdin and stderr on a fresh
// pseudo-terminal in cooked mode with echo on, as in a shell. As soon as
// the prompt is on the screen, act is called with the master side (to
// type) and must not block. With unblock, a newline is typed after Token
// returns to end a read Token left pending. It returns Token's result and
// everything that appeared on the terminal.
func ptyPrompt(t *testing.T, unblock bool, act func(ptmx *os.File)) (code, screen string, err error) {
	t.Helper()
	ptmx, tty, oerr := pty.Open()
	if oerr != nil {
		t.Skipf("pty unavailable: %v", oerr)
	}
	defer ptmx.Close()
	if !echoOn(t, tty) {
		t.Fatal("a new pty must start with echo on")
	}
	var (
		mu       sync.Mutex
		out      bytes.Buffer
		prompted = make(chan struct{})
		done     = make(chan struct{})
	)
	go func() {
		defer close(done)
		var once sync.Once
		buf := make([]byte, 1024)
		for {
			n, err := ptmx.Read(buf)
			mu.Lock()
			out.Write(buf[:n])
			if strings.Contains(out.String(), "MFA 코드 입력 (") {
				once.Do(func() { close(prompted) })
			}
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() {
		select {
		case <-prompted:
			act(ptmx)
		case <-time.After(10 * time.Second):
		}
	}()
	p := &prompter{stdin: tty, stderr: tty, interactive: func() bool { return true }, serial: "arn:x", timeout: 5 * time.Second}
	code, err = p.Token()
	if !echoOn(t, tty) {
		t.Error("echo was not restored after the prompt")
	}
	if unblock {
		_, _ = ptmx.Write([]byte("\n"))
	}
	_ = tty.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("pty reader did not stop")
	}
	mu.Lock()
	defer mu.Unlock()
	return code, out.String(), err
}

func echoOn(t *testing.T, f *os.File) bool {
	t.Helper()
	st, err := unix.IoctlGetTermios(int(f.Fd()), ioctlGetTermios) //nolint:gosec // fd fits int
	if err != nil {
		t.Fatal(err)
	}
	return st.Lflag&unix.ECHO != 0
}

// The code typed the moment the prompt appears must not be echoed: echo
// goes off before the prompt is printed.
func TestMFAPromptTTYNoEcho(t *testing.T) {
	for i := range 10 {
		code, screen, err := ptyPrompt(t, false, func(ptmx *os.File) { _, _ = ptmx.Write([]byte("482916\n")) })
		if err != nil || code != "482916" {
			t.Fatalf("run %d: code %q err %v", i, code, err)
		}
		if strings.Contains(screen, "482916") {
			t.Fatalf("run %d: MFA code echoed: %q", i, screen)
		}
		if !strings.HasSuffix(screen, "): \r\n") {
			t.Fatalf("run %d: the prompt line must end after Enter: %q", i, screen)
		}
	}
}

// ^D on an empty line ends the input on a terminal (term.ReadPassword
// would ignore it and wait for the timeout).
func TestMFAPromptTTYCtrlD(t *testing.T) {
	start := time.Now()
	_, _, err := ptyPrompt(t, false, func(ptmx *os.File) { _, _ = ptmx.Write([]byte{4}) })
	if err == nil || err.Error() != "MFA 코드를 읽을 수 없습니다: EOF" {
		t.Fatalf("^D: %v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("^D took %s", d)
	}
}

// ^C (SIGINT) aborts the prompt and gives the terminal its echo back.
func TestMFAPromptTTYInterrupt(t *testing.T) {
	if signal.Ignored(syscall.SIGINT) {
		// Started as a background job of a non-interactive shell: the
		// prompt leaves an ignored SIGINT alone, so the self-sent one
		// would be dropped and the prompt would only time out.
		t.Skip("SIGINT is ignored by this process")
	}
	_, _, err := ptyPrompt(t, true, func(*os.File) { _ = syscall.Kill(os.Getpid(), syscall.SIGINT) })
	if err == nil || err.Error() != "MFA 코드를 읽을 수 없습니다: 입력이 취소되었습니다." {
		t.Fatalf("^C: %v", err)
	}
}

// Ctrl-\ (SIGQUIT) and SIGHUP while echo is off end the prompt like ^C:
// the terminal gets its echo back (checked by ptyPrompt) and the process
// neither dumps goroutines over a silent terminal nor dies with echo off.
func TestMFAPromptTTYQuitAndHangup(t *testing.T) {
	for _, s := range []syscall.Signal{syscall.SIGQUIT, syscall.SIGHUP} {
		t.Run(s.String(), func(t *testing.T) {
			if signal.Ignored(s) {
				// Started under nohup: the prompt leaves an ignored
				// signal alone, so sending it here would test nothing.
				t.Skipf("%v is ignored by this process", s)
			}
			_, _, err := ptyPrompt(t, true, func(*os.File) { _ = syscall.Kill(os.Getpid(), s) })
			if err == nil || err.Error() != "MFA 코드를 읽을 수 없습니다: 입력이 취소되었습니다." {
				t.Fatalf("%v: %v", s, err)
			}
		})
	}
}
