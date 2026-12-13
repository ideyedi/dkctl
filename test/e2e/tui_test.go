// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build e2e && !windows

package e2e

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"
)

// lockedBuffer collects PTY output from a reader goroutine.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestTUIE2ERunsAgainstCluster starts the embedded k9s in a pseudo-terminal
// against the e2e cluster, waits until it lists namespaces, quits it and
// checks that every k9s file landed under DKCTL_HOME (M2, 5.5.4, 9.4).
func TestTUIE2ERunsAgainstCluster(t *testing.T) {
	e := newClusterEnv(t)
	bin := dkctlBin(t)

	cmd := exec.Command(bin, "tui", "-c", "ns")
	cmd.Env = e.Environ("TERM=xterm-256color", "COLORTERM=truecolor")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 140})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := &lockedBuffer{}
	go func() { _, _ = io.Copy(out, f) }()

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	deadline := time.Now().Add(90 * time.Second)
	for !strings.Contains(out.String(), "kube-system") {
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("k9s never listed kube-system; screen output:\n%q", tail(out.String(), 4000))
		}
		select {
		case err := <-done:
			t.Fatalf("dkctl tui exited early (%v); output:\n%q", err, tail(out.String(), 4000))
		case <-time.After(250 * time.Millisecond):
		}
	}

	// Quit with the k9s command prompt.
	if _, err := f.Write([]byte(":q\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("dkctl tui exit: %v", err)
		}
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("dkctl tui did not exit after :q")
	}

	k9sDir := filepath.Join(e.DkctlHome, "k9s")
	if _, err := os.Stat(filepath.Join(k9sDir, "config.yaml")); err != nil {
		t.Fatalf("k9s config.yaml not under DKCTL_HOME: %v", err)
	}
	cfg, _ := os.ReadFile(filepath.Join(k9sDir, "config.yaml"))
	for _, want := range []string{"skipLatestRevCheck: true", "enable: false"} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("k9s config.yaml lacks %q:\n%s", want, cfg)
		}
	}
	if _, err := os.Stat(filepath.Join(e.DkctlHome, "logs", "k9s", "k9s.log")); err != nil {
		t.Errorf("k9s log not under DKCTL_HOME/logs/k9s: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.DkctlHome, "cache", "kube")); err != nil {
		t.Errorf("kube discovery cache not under DKCTL_HOME/cache/kube: %v", err)
	}
	// e.AssertUntouched (registered by newClusterEnv) checks ~/.kube,
	// ~/.aws and every default k9s directory at cleanup.
}

// startTUI starts cmd in a new session whose controlling terminal is a
// fresh pseudo-terminal. It returns the terminal modes before the start,
// a function reading them now, the collected output and the exit channel.
func startTUI(t *testing.T, cmd *exec.Cmd) (before *term.State, modes func() (*term.State, error), out *lockedBuffer, done chan error) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ptmx.Close(); _ = tty.Close() })
	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: 40, Cols: 140}); err != nil {
		t.Fatal(err)
	}
	if before, err = term.GetState(int(tty.Fd())); err != nil {
		t.Fatal(err)
	}
	modes = func() (*term.State, error) {
		st, err := term.GetState(int(tty.Fd()))
		if err != nil {
			// Some systems refuse once the terminal belonged to another
			// session; the master side reports the same modes.
			st, err = term.GetState(int(ptmx.Fd()))
		}
		return st, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out = &lockedBuffer{}
	go func() { _, _ = io.Copy(out, ptmx) }()
	done = make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return before, modes, out, done
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

// TestTUIE2ESigtermRestoresTerminal sends SIGTERM to a running dkctl tui:
// it must exit within 30 s (M2) and leave the terminal as it found it
// (termios, main screen, visible cursor).
func TestTUIE2ESigtermRestoresTerminal(t *testing.T) {
	e := newClusterEnv(t)
	bin := dkctlBin(t)

	cmd := exec.Command(bin, "tui", "-c", "ns")
	cmd.Env = e.Environ("TERM=xterm-256color", "COLORTERM=truecolor")
	before, modes, out, done := startTUI(t, cmd)

	deadline := time.Now().Add(90 * time.Second)
	for !strings.Contains(out.String(), "kube-system") {
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("k9s never listed kube-system; screen output:\n%q", tail(out.String(), 4000))
		}
		select {
		case err := <-done:
			t.Fatalf("dkctl tui exited early (%v); output:\n%q", err, tail(out.String(), 4000))
		case <-time.After(250 * time.Millisecond):
		}
	}
	mark := len(out.String())
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if c := exitCode(err); c != 128+int(syscall.SIGTERM) {
			t.Errorf("exit code %d (%v), want %d", c, err, 128+int(syscall.SIGTERM))
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("dkctl tui did not exit within 30s of SIGTERM")
	}
	time.Sleep(200 * time.Millisecond) // drain the pty
	if after := out.String()[mark:]; !strings.Contains(after, "\x1b[?1049l") || !strings.Contains(after, "\x1b[?25h") {
		t.Errorf("alternate screen/cursor not restored; output after SIGTERM: %q", after)
	}
	after, err := modes()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Error("terminal modes not restored after SIGTERM")
	}
	if _, err := os.Stat(filepath.Join(e.DkctlHome, "logs", "k9s", "k9s.log")); err != nil {
		t.Errorf("k9s log not under DKCTL_HOME/logs/k9s: %v", err)
	}
}

// TestTUIE2EEarlyErrors checks the errors dkctl reports before k9s starts:
// a missing --context and a missing terminal give one Korean line and no
// k9s usage text.
func TestTUIE2EEarlyErrors(t *testing.T) {
	e := newClusterEnv(t)
	bin := dkctlBin(t)

	cmd := exec.Command(bin, "tui", "--context", "nope")
	cmd.Env = e.Environ("TERM=xterm-256color")
	_, _, out, done := startTUI(t, cmd)
	select {
	case err := <-done:
		if c := exitCode(err); c != 1 {
			t.Errorf("missing context: exit code %d", c)
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("dkctl tui --context nope did not exit")
	}
	time.Sleep(200 * time.Millisecond)
	got := out.String()
	if !strings.Contains(got, `kubeconfig에 없는 컨텍스트입니다: "nope". 사용 가능:`) || strings.Contains(got, "Usage:") {
		t.Errorf("missing context output: %q", got)
	}

	// A --kubeconfig file that does not exist is reported as such, not as
	// a missing context.
	missing := filepath.Join(t.TempDir(), "missing.kc")
	cmd = exec.Command(bin, "tui", "--kubeconfig="+missing, "--context", "nope")
	cmd.Env = e.Environ("TERM=xterm-256color")
	_, _, out, done = startTUI(t, cmd)
	select {
	case err := <-done:
		if c := exitCode(err); c != 1 {
			t.Errorf("missing kubeconfig: exit code %d", c)
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("dkctl tui --kubeconfig <missing> did not exit")
	}
	time.Sleep(200 * time.Millisecond)
	if got := out.String(); !strings.Contains(got, "--kubeconfig 파일이 없습니다: "+missing) || strings.Contains(got, "컨텍스트입니다") || strings.Contains(got, "Usage:") {
		t.Errorf("missing kubeconfig output: %q", got)
	}

	// No controlling terminal at all (new session, pipes only).
	cmd = exec.Command(bin, "tui")
	cmd.Env = e.Environ("TERM=xterm-256color")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if c := exitCode(err); c != 1 {
		t.Errorf("no tty: exit code %d", c)
	}
	if got := stderr.String(); !strings.Contains(got, "오류: dkctl tui는 터미널(TTY)에서 실행해야 합니다") || strings.Contains(got, "Usage:") {
		t.Errorf("no tty stderr: %q", got)
	}
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
