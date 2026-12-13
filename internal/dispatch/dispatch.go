// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package dispatch decides, before any cobra tree is built, whether the
// process runs as kubectl or as dkctl.
package dispatch

import (
	"path/filepath"
	"strings"
)

// Mode is the selected entry point.
type Mode int

const (
	// ModeDkctl runs the dkctl cobra root.
	ModeDkctl Mode = iota
	// ModeKubectl runs the embedded kubectl.
	ModeKubectl
)

// Result is the outcome of Resolve.
type Result struct {
	Mode Mode
	// Args are the kubectl arguments (without argv[0]) in ModeKubectl, or
	// the dkctl arguments (without argv[0]) in ModeDkctl.
	Args []string
	// ViaArgv0 is true when kubectl mode was selected because the executable
	// name is kubectl (shim).
	ViaArgv0 bool
	// Home is the --home value given before "kubectl" in a completion
	// request ("dkctl __complete --home X kubectl ..."), or "".
	Home string
}

// IsKubectlName reports whether argv0 names a kubectl executable:
// base name, lower-cased, with a trailing ".exe" removed, equals "kubectl".
// filepath.Base only understands the OS-specific separator.
func IsKubectlName(argv0 string) bool {
	name := strings.ToLower(filepath.Base(argv0))
	name = strings.TrimSuffix(name, ".exe")
	return name == "kubectl"
}

// Resolve applies the early dispatch rules to os.Args.
func Resolve(argv []string) Result {
	if len(argv) == 0 {
		return Result{Mode: ModeDkctl, Args: []string{}}
	}
	rest := argv[1:]
	// 1) argv[0] is kubectl.
	if IsKubectlName(argv[0]) {
		return Result{Mode: ModeKubectl, Args: clone(rest), ViaArgv0: true}
	}
	// 2) dkctl kubectl ...
	if len(rest) >= 1 && rest[0] == "kubectl" {
		return Result{Mode: ModeKubectl, Args: clone(rest[1:])}
	}
	// 3) dkctl __complete [global flags] kubectl ... -> kubectl __complete ...
	if len(rest) >= 2 && (rest[0] == "__complete" || rest[0] == "__completeNoDesc") {
		h, n := skipGlobalFlags(rest[1:])
		if k := 1 + n; k < len(rest) && rest[k] == "kubectl" {
			args := append([]string{rest[0]}, rest[k+1:]...)
			return Result{Mode: ModeKubectl, Args: args, Home: h}
		}
	}
	// 4) dkctl.
	return Result{Mode: ModeDkctl, Args: clone(rest)}
}

// skipGlobalFlags skips leading "--home X", "--home=X", "--log-level X" and
// "--log-level=X" tokens (the grammar of cli.StripGlobalFlags, which this
// package cannot import) and returns the last --home value and the index of
// the first other token. A flag with a missing or empty value stops the
// scan, so that dkctl itself completes it.
func skipGlobalFlags(args []string) (homeValue string, next int) {
	i := 0
	for i < len(args) {
		a := args[i]
		switch {
		case a == "--home" || a == "--log-level":
			if i+1 >= len(args) || args[i+1] == "" {
				return homeValue, i
			}
			if a == "--home" {
				homeValue = args[i+1]
			}
			i += 2
		case strings.HasPrefix(a, "--home="):
			v := strings.TrimPrefix(a, "--home=")
			if v == "" {
				return homeValue, i
			}
			homeValue = v
			i++
		case strings.HasPrefix(a, "--log-level=") && a != "--log-level=":
			i++
		default:
			return homeValue, i
		}
	}
	return homeValue, i
}

func clone(s []string) []string {
	out := make([]string, len(s))
	copy(out, s)
	return out
}
