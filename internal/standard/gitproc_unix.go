// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build unix

package standard

import (
	"os"
	"os/exec"
	"syscall"
)

// configureGitProcess makes a cancelled git call kill git together with
// the helpers it started (git-remote-https, ssh, index-pack), so nothing
// keeps writing into the staging directory after sync gave up.
//
// git runs in its own process group only when there is no controlling
// terminal: a process outside the foreground group that reads the
// terminal (credential, passphrase or host key prompts) would be stopped
// by SIGTTIN. With a terminal, Ctrl-C reaches git directly and a
// cancellation kills git itself (exec's default).
func configureGitProcess(cmd *exec.Cmd) {
	if hasControllingTerminal() {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// A negative pid signals the whole process group.
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}

// hasControllingTerminal reports whether the process has a terminal git
// or ssh could prompt on.
var hasControllingTerminal = func() bool {
	f, err := os.Open("/dev/tty")
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}
