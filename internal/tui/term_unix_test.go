// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build !windows

package tui

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/ideyedi/dkctl/internal/home"
)

// ptyPair opens a pseudo-terminal; tty plays /dev/tty, the master side
// collects what is written to it.
func ptyPair(t *testing.T) (tty *os.File, out *safeBuffer) {
	t.Helper()
	master, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { _ = master.Close(); _ = tty.Close() })
	out = &safeBuffer{}
	go func() { _, _ = io.Copy(out, master) }()
	return tty, out
}

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// guardExits starts guardTerminal on tty with exitFunc captured.
func guardExits(t *testing.T, tty *os.File, cleanup func()) (codes chan int, release func()) {
	t.Helper()
	oldExit, oldPoll := exitFunc, rawPollInterval
	t.Cleanup(func() { exitFunc, rawPollInterval = oldExit, oldPoll })
	rawPollInterval = 5 * time.Millisecond
	codes = make(chan int, 4)
	exitFunc = func(code int) { codes <- code }
	release = guardTerminal(tty, cleanup)
	t.Cleanup(release)
	return codes, release
}

func waitCode(t *testing.T, codes chan int) int {
	t.Helper()
	select {
	case c := <-codes:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("guard did not exit")
		return 0
	}
}

func TestGuardTerminalRestoresOnSIGTERM(t *testing.T) {
	tty, out := ptyPair(t)
	fd := int(tty.Fd())
	before, err := term.GetState(fd)
	if err != nil {
		t.Fatal(err)
	}
	var cleaned atomic.Bool
	codes, _ := guardExits(t, tty, func() { cleaned.Store(true) })
	// What tcell does when k9s starts.
	if _, err := term.MakeRaw(fd); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if c := waitCode(t, codes); c != 128+int(syscall.SIGTERM) {
		t.Fatalf("exit code %d", c)
	}
	after, err := term.GetState(fd)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("termios not restored")
	}
	if !cleaned.Load() {
		t.Error("cleanup did not run before exit")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !bytes.Contains([]byte(out.String()), []byte("\x1b[?1049l\x1b[?25h")) {
		if time.Now().After(deadline) {
			t.Fatalf("reset sequence not written: %q", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestGuardTerminalSIGINT(t *testing.T) {
	tty, _ := ptyPair(t)
	fd := int(tty.Fd())
	saved, err := term.GetState(fd)
	if err != nil {
		t.Fatal(err)
	}
	codes, _ := guardExits(t, tty, nil)

	// k9s switches to raw mode, then suspends itself to run a foreground
	// command (terminal back in cooked mode): a keyboard Ctrl-C belongs to
	// that command and k9s.
	if _, err := term.MakeRaw(fd); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // let the poller see raw mode
	if err := term.Restore(fd, saved); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-codes:
		t.Fatalf("exited (%d) on a Ctrl-C for a k9s command", c)
	case <-time.After(200 * time.Millisecond):
	}

	// An external SIGINT while the TUI owns the terminal restores and exits.
	if _, err := term.MakeRaw(fd); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if c := waitCode(t, codes); c != 128+int(syscall.SIGINT) {
		t.Fatalf("exit code %d", c)
	}
}

// A foreground command k9s runs (less, watch, top) sets its own termios
// but keeps ISIG: a keyboard Ctrl-C reaches dkctl too and belongs to that
// command, so the TUI session must survive it.
func TestGuardTerminalSIGINTInForegroundCommand(t *testing.T) {
	tty, _ := ptyPair(t)
	fd := int(tty.Fd())
	saved, err := term.GetState(fd)
	if err != nil {
		t.Fatal(err)
	}
	codes, _ := guardExits(t, tty, nil)
	if _, err := term.MakeRaw(fd); err != nil { // tcell
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)               // let the poller see raw mode
	if err := term.Restore(fd, saved); err != nil { // k9s suspends
		t.Fatal(err)
	}
	// less: no canonical mode, no echo, ISIG kept.
	st, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		t.Fatal(err)
	}
	st.Lflag &^= unix.ICANON | unix.ECHO
	st.Lflag |= unix.ISIG
	if err := unix.IoctlSetTermios(fd, ioctlSetTermios, st); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-codes:
		t.Fatalf("exited (%d) on a Ctrl-C for a foreground command", c)
	case <-time.After(300 * time.Millisecond):
	}
	if on, err := keyboardSignals(fd); err != nil || !on {
		t.Fatalf("keyboardSignals = %v, %v; want true", on, err)
	}
	// SIGTERM still restores the terminal and exits.
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if c := waitCode(t, codes); c != 128+int(syscall.SIGTERM) {
		t.Fatalf("exit code %d", c)
	}
}

func TestGuardTerminalSIGINTBeforeTUIExits(t *testing.T) {
	tty, _ := ptyPair(t)
	codes, _ := guardExits(t, tty, nil)
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if c := waitCode(t, codes); c != 130 {
		t.Fatalf("exit code %d", c)
	}
}

func TestPrivateUmask(t *testing.T) {
	restore := privateUmask()
	dir := filepath.Join(t.TempDir(), "d")
	err := os.Mkdir(dir, 0o744)
	restore()
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("mode %o", st.Mode().Perm())
	}
}

// Run sets the private umask around k9s: what k9s and client-go create
// while the TUI runs is 0700/0600, and the umask is restored afterwards.
func TestRunPrivateUmaskWhileK9sRuns(t *testing.T) {
	e := newRunEnv(t)
	prev := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(prev) })
	dir := filepath.Join(e.p.K9sDir(), "screen-dumps", "ctx")
	file := filepath.Join(dir, "dump.csv")
	e.k9sRun = func() {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(file, nil, 0o644); err != nil {
			t.Error(err)
		}
	}
	if code := e.run(Hooks{}, "-c", "pods"); code != 0 {
		t.Fatalf("code %d: %s", code, e.stderr.String())
	}
	for path, want := range map[string]os.FileMode{dir: 0o700, file: 0o600} {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s mode %o, want %o", path, st.Mode().Perm(), want)
		}
	}
	if got := syscall.Umask(0o022); got != 0o022 {
		t.Errorf("umask after Run %o, want 022", got)
	}
}

// TERM=dumb (Emacs shell, some IDE consoles) or no TERM: one Korean line
// before k9s, instead of k9s's English error and usage text.
func TestRunRejectsUnusableTERM(t *testing.T) {
	for term, want := range map[string]string{
		"dumb": "오류: TERM=dumb 터미널에서는 dkctl tui를 실행할 수 없습니다. TERM=xterm-256color 등으로 설정하세요\n",
		"":     "오류: TERM이 설정되지 않아 dkctl tui를 실행할 수 없습니다. TERM=xterm-256color 등으로 설정하세요\n",
	} {
		e := newRunEnv(t)
		t.Setenv("TERM", term)
		applied := false
		h := Hooks{AutoApply: func(home.Paths, string) (bool, error) { applied = true; return true, nil }}
		if code := e.run(h, "-c", "pods"); code != 1 || e.k9sCalled || applied {
			t.Fatalf("TERM=%q: code %d k9s %v applied %v", term, code, e.k9sCalled, applied)
		}
		if e.stderr.String() != want {
			t.Fatalf("TERM=%q: stderr %q", term, e.stderr.String())
		}
		// info needs no terminal.
		e.stderr.Reset()
		if code := e.run(Hooks{}, "info"); code != 0 || !e.k9sCalled {
			t.Fatalf("TERM=%q info: code %d", term, code)
		}
	}
}
