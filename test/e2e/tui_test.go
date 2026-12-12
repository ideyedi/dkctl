// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build e2e && !windows

package e2e

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/ideyedi/dkctl/test/testenv"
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
	bin := testenv.BuildDkctl(t)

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

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
