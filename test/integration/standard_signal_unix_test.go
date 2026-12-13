// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration && dkctltest && unix

package integration

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSyncSIGTERMStopsGitAndCleansUp sends SIGTERM to a running `dkctl
// config sync` whose git clone hangs in a helper process. dkctl must cancel
// git, kill git's process group (helpers included), remove the staging
// directory and report the kept configuration with exit code 1, instead of
// dying on the signal and leaving git writing into standard/.
func TestSyncSIGTERMStopsGitAndCleansUp(t *testing.T) {
	e, p := stdEnv(t)
	bin := dkctlBin(t)
	r := newStdRepo(t, "")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}

	// A git wrapper whose clone starts a helper (like git-remote-https or
	// ssh) and hangs; every other call runs the real git.
	fakeDir := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "helper.pid")
	script := "#!/bin/sh\nfor a in \"$@\"; do\n  if [ \"$a\" = clone ]; then\n    sleep 120 &\n    echo $! > \"$DKCTL_FAKE_GIT_PID\"\n    wait\n    exit 1\n  fi\ndone\nexec '" + realGit + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: test helper must be executable
		t.Fatal(err)
	}

	cmd := exec.Command(bin, "config", "sync", "--repo", r.URL, "--ref", "stable")
	cmd.Env = e.Environ("PATH="+fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"), "DKCTL_FAKE_GIT_PID="+pidFile)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// A new session has no controlling terminal, as under a service
	// manager or CI: git then runs in its own process group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var pid int
	deadline := time.Now().Add(30 * time.Second)
	for pid == 0 {
		select {
		case err := <-done:
			t.Fatalf("sync ended before the clone: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("clone did not start\nstderr: %s", stderr.String())
		}
		if data, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(data), "\n") {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	var waitErr error
	select {
	case waitErr = <-done:
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("sync did not end after SIGTERM\nstderr: %s", stderr.String())
	}
	var ee *exec.ExitError
	if !errors.As(waitErr, &ee) {
		t.Fatalf("sync after SIGTERM: %v\nstderr: %s", waitErr, stderr.String())
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		t.Fatalf("dkctl was killed by %v instead of handling SIGTERM\nstderr: %s", ws.Signal(), stderr.String())
	}
	if ee.ExitCode() != 1 || !strings.Contains(stderr.String(), "표준 설정 동기화가 중단되었습니다.") || !strings.Contains(stderr.String(), "기존 설정 없음") {
		t.Errorf("exit %d\nstderr: %s", ee.ExitCode(), stderr.String())
	}
	noLeftovers(t, p)
	if _, err := os.Stat(p.StandardCurrent()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("current/ after an interrupted first sync: %v", err)
	}
	gone := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(gone) {
			t.Fatalf("git helper %d still running after SIGTERM", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
