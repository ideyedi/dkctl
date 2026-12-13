// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration && !windows

package integration

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/ideyedi/dkctl/internal/eksauth/fakests"
)

// Ctrl-\ typed at the MFA prompt (SIGQUIT from the terminal's line
// discipline, the pty being dkctl's controlling terminal) ends the prompt
// with a short Korean message and exit 1: no goroutine dump, echo back on.
func TestEKSTokenMFACtrlBackslash(t *testing.T) {
	e, bin := eksSetup(t)
	srv := fakests.New()
	defer srv.Close()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("pty unavailable: %v", err)
	}
	defer ptmx.Close()
	cmd := exec.Command(bin, eksTokenArgs("role-mfa")...)
	cmd.Env = e.Environ("AWS_ENDPOINT_URL_STS=" + srv.URL)
	var out bytes.Buffer
	cmd.Stdin, cmd.Stderr, cmd.Stdout = tty, tty, &out
	// Stdin (fd 0) becomes the controlling terminal of a new session, so
	// ^\ on the pty raises SIGQUIT in dkctl as in a shell.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var (
		mu       sync.Mutex
		screen   bytes.Buffer
		prompted = make(chan struct{})
		done     = make(chan struct{})
	)
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		var once sync.Once
		for {
			n, err := ptmx.Read(buf)
			mu.Lock()
			screen.Write(buf[:n])
			if strings.Contains(screen.String(), "MFA 코드 입력 (") {
				once.Do(func() { close(prompted) })
			}
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	select {
	case <-prompted:
		// The prompt is up, so echo is off; this also proves ttyEchoOn
		// reads the settings dkctl changed.
		if ttyEchoOn(t, ptmx) {
			_ = cmd.Process.Kill()
			t.Fatal("echo still on at the MFA prompt")
		}
		_, _ = ptmx.Write([]byte{0x1c}) // ^\
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("MFA prompt did not appear")
	}
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()
	var werr error
	select {
	case werr = <-waitErr:
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("dkctl did not exit after ^\\")
	}
	code := 0
	var ee *exec.ExitError
	if errors.As(werr, &ee) {
		code = ee.ExitCode()
	} else if werr != nil {
		t.Fatal(werr)
	}
	// Echo must be back on. The slave may be revoked once its session
	// leader exited (macOS), so the settings are read on the master side,
	// which shares them with the slave.
	echo := ttyEchoOn(t, ptmx)
	_ = tty.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	mu.Lock()
	got := screen.String()
	mu.Unlock()
	if code != 1 || out.Len() != 0 {
		t.Fatalf("exit %d, stdout %q\n%s", code, out.String(), got)
	}
	if !strings.Contains(got, "MFA 코드를 읽을 수 없습니다: 입력이 취소되었습니다.") {
		t.Fatalf("terminal output %q", got)
	}
	if strings.Contains(got, "goroutine ") || strings.Contains(got, "SIGQUIT") {
		t.Fatalf("goroutine dump on the terminal: %q", got)
	}
	if !echo {
		t.Fatal("terminal echo left off")
	}
	if calls := srv.AssumeRoleCalls(); len(calls) != 0 {
		t.Fatalf("AssumeRole calls %+v", calls)
	}
}

// ttyEchoOn reads the terminal settings of f (a pty side) with stty(1),
// which needs no per-OS ioctl numbers.
func ttyEchoOn(t *testing.T, f *os.File) bool {
	t.Helper()
	c := exec.Command("stty", "-a")
	c.Stdin = f
	b, err := c.Output()
	if err != nil {
		t.Skipf("stty: %v", err)
	}
	for _, f := range strings.Fields(string(b)) {
		switch f {
		case "echo":
			return true
		case "-echo":
			return false
		}
	}
	t.Fatalf("no echo flag in stty output: %q", b)
	return false
}
