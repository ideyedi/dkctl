// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build unix

package standard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestCancelKillsGitProcessGroup checks that cancelling a git call (Ctrl-C
// or SIGTERM on sync) kills git together with the helpers it started, so
// nothing keeps writing into the staging directory. The fake git starts a
// child the way git starts git-remote-https or ssh.
func TestCancelKillsGitProcessGroup(t *testing.T) {
	prev := hasControllingTerminal
	hasControllingTerminal = func() bool { return false }
	t.Cleanup(func() { hasControllingTerminal = prev })

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "helper.pid")
	fake := filepath.Join(dir, "git")
	script := "#!/bin/sh\nsleep 60 &\necho $! > \"$DKCTL_FAKE_GIT_PID\"\nwait\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil { //nolint:gosec // G306: test helper must be executable
		t.Fatal(err)
	}
	t.Setenv("DKCTL_FAKE_GIT_PID", pidFile)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		err     error
		elapsed time.Duration
	}
	done := make(chan result, 1)
	start := time.Now()
	go func() {
		_, err := runGit(ctx, fake, gitCall{Args: []string{"clone"}, Timeout: time.Minute})
		done <- result{err, time.Since(start)}
	}()

	var pid int
	deadline := time.Now().Add(10 * time.Second)
	for pid == 0 {
		if time.Now().After(deadline) {
			t.Fatal("fake git did not start its helper")
		}
		if data, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(data), "\n") {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	cancel()

	var r result
	select {
	case r = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("runGit did not return after cancel")
	}
	var ge *gitError
	if !errors.As(r.err, &ge) || !ge.Canceled {
		t.Fatalf("want a cancelled gitError, got %v", r.err)
	}
	// The helper keeps git's stdout/stderr open: without the group kill
	// runGit only returns after WaitDelay (5s) and the helper lives on.
	if r.elapsed > 4*time.Second {
		t.Errorf("runGit took %v: the helper kept the pipes open", r.elapsed)
	}
	gone := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(gone) {
			t.Fatalf("helper %d still running after the git call was cancelled", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestConfigureGitProcessWithTerminal checks that with a controlling
// terminal git stays in dkctl's process group (prompts must not be stopped
// by SIGTTIN) and keeps exec's default cancellation.
func TestConfigureGitProcessWithTerminal(t *testing.T) {
	prev := hasControllingTerminal
	t.Cleanup(func() { hasControllingTerminal = prev })

	hasControllingTerminal = func() bool { return true }
	cmd := gitCmd(t.Context(), "git", gitCall{Args: []string{"version"}})
	if cmd.SysProcAttr != nil && cmd.SysProcAttr.Setpgid {
		t.Error("Setpgid with a terminal")
	}

	hasControllingTerminal = func() bool { return false }
	cmd = gitCmd(t.Context(), "git", gitCall{Args: []string{"version"}})
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid || cmd.Cancel == nil || cmd.WaitDelay == 0 {
		t.Errorf("no process group: %+v cancel=%v waitDelay=%v", cmd.SysProcAttr, cmd.Cancel != nil, cmd.WaitDelay)
	}
}
