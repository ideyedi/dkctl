// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build !unix

package standard

import "os/exec"

// configureGitProcess keeps exec's default: a cancelled git call kills the
// git process.
func configureGitProcess(*exec.Cmd) {}
