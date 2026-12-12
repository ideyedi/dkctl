// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
)

// git timeouts (6.2.2 step 4).
const (
	gitNetworkTimeout  = 120 * time.Second
	gitLsRemoteTimeout = 15 * time.Second
	gitLocalTimeout    = 60 * time.Second
)

// Minimum git version for SSH signature verification.
var minSigningGit = [3]int{2, 34, 0}

// stdinIsTerminal reports whether stdin is a terminal (replaced in tests).
var stdinIsTerminal = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

// lookGit finds the git executable (replaced in tests).
var lookGit = func() (string, error) { return exec.LookPath("git") }

// gitCall is one git invocation. All git calls are assembled by gitCmd so
// the safety rules of 6.2.2 step 4 apply everywhere.
type gitCall struct {
	// Dir is the working directory ("" = current directory).
	Dir string
	// Config are extra `-c key=value` settings.
	Config []string
	// Args are the subcommand and its options.
	Args []string
	// Pos are positional arguments. They are always placed after an
	// options terminator: "--" or, for subcommands where "--" starts a
	// pathspec (checkout), "--end-of-options".
	Pos []string
	// EndOfOptions selects "--end-of-options" instead of "--".
	EndOfOptions bool
	// Timeout bounds the call.
	Timeout time.Duration
}

// gitArgv returns the full argument list (without the git binary).
func gitArgv(c gitCall, goos string) []string {
	argv := []string{"-c", "core.autocrlf=false", "-c", "protocol.ext.allow=never"}
	if goos == "windows" {
		argv = append(argv, "-c", "core.longpaths=true")
	}
	for _, kv := range c.Config {
		argv = append(argv, "-c", kv)
	}
	argv = append(argv, c.Args...)
	if len(c.Pos) > 0 {
		if c.EndOfOptions {
			argv = append(argv, "--end-of-options")
		} else {
			argv = append(argv, "--")
		}
		argv = append(argv, c.Pos...)
	}
	return argv
}

// gitEnv returns the environment additions for git (6.2.2 step 4).
func gitEnv(interactive bool) []string {
	env := []string{"GIT_ALLOW_PROTOCOL=https:ssh:file", "LC_ALL=C"}
	if !interactive {
		env = append(env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	}
	return env
}

// strippedGitVars are inherited variables that would make git operate on a
// repository other than the one in gitCall.Dir (the list printed by `git
// rev-parse --local-env-vars` plus discovery settings) or inject config
// that overrides ours. Git hooks export some of them.
var strippedGitVars = map[string]bool{
	"GIT_DIR":                          true,
	"GIT_WORK_TREE":                    true,
	"GIT_INDEX_FILE":                   true,
	"GIT_OBJECT_DIRECTORY":             true,
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	"GIT_COMMON_DIR":                   true,
	"GIT_NAMESPACE":                    true,
	"GIT_PREFIX":                       true,
	"GIT_CEILING_DIRECTORIES":          true,
	"GIT_DISCOVERY_ACROSS_FILESYSTEM":  true,
	"GIT_GRAFT_FILE":                   true,
	"GIT_REPLACE_REF_BASE":             true,
	"GIT_SHALLOW_FILE":                 true,
	"GIT_NO_REPLACE_OBJECTS":           true,
	"GIT_IMPLICIT_WORK_TREE":           true,
	"GIT_INTERNAL_SUPER_PREFIX":        true,
}

// gitBaseEnv filters environ (os.Environ form) for git: repository
// selection and config injection variables are removed. Names are compared
// case-insensitively (Windows environment names are).
func gitBaseEnv(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		up := strings.ToUpper(name)
		if strippedGitVars[up] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// gitCmd builds the exec.Cmd for c. Timeouts are applied by runGit
// through ctx.
func gitCmd(ctx context.Context, gitBin string, c gitCall) *exec.Cmd {
	cmd := exec.CommandContext(ctx, gitBin, gitArgv(c, runtime.GOOS)...)
	cmd.Dir = c.Dir
	interactive := stdinIsTerminal()
	cmd.Env = append(gitBaseEnv(os.Environ()), gitEnv(interactive)...)
	if interactive {
		cmd.Stdin = os.Stdin
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// gitError is a failed git call.
type gitError struct {
	Args     []string
	Stderr   string // raw; redact before showing
	TimedOut bool
	Err      error
}

func (e *gitError) Error() string {
	msg := RedactGitStderr(strings.TrimSpace(e.Stderr))
	if e.TimedOut {
		msg = "시간 초과 " + msg
	}
	sub := ""
	if len(e.Args) > 0 {
		sub = e.Args[0]
	}
	return fmt.Sprintf("git %s: %v: %s", sub, e.Err, msg)
}

func (e *gitError) Unwrap() error { return e.Err }

// runGit runs c with its timeout and returns trimmed stdout.
func runGit(ctx context.Context, gitBin string, c gitCall) (string, error) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = gitLocalTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := gitCmd(ctx, gitBin, c)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", &gitError{
			Args:     c.Args,
			Stderr:   stderr.String(),
			TimedOut: errors.Is(ctx.Err(), context.DeadlineExceeded),
			Err:      err,
		}
	}
	return strings.TrimSpace(stdout.String()), nil
}

// failureKind is the classified cause of a git failure.
type failureKind int

const (
	failOther failureKind = iota
	failNetwork
	failAuth
	failRef
)

// Heuristics over git stderr with LC_ALL=C (6.2.2 table). Order matters:
// auth and ref patterns are checked before the broad network ones.
var (
	authPatterns = []string{
		"authentication failed",
		"could not read username",
		"could not read password",
		"terminal prompts disabled",
		"permission denied (publickey",
		"permission denied, please try again",
		"http basic: access denied",
		"the requested url returned error: 401",
		"the requested url returned error: 403",
		"invalid username or password",
		"access denied",
		"repository not found",
		"host key verification failed",
	}
	refPatterns = []string{
		"remote branch",                // "Remote branch X not found in upstream origin"
		"couldn't find remote ref",     // fetch of a missing ref
		"not our ref",                  // SHA not advertised/allowed
		"unadvertised object",          // SHA not allowed
		"reference is not a tree",      // checkout of a missing SHA
		"unable to read tree",          // checkout of a missing SHA (git >= 2.4x)
		"did not match any file",       // checkout of a missing SHA (pathspec)
		"unknown revision",             // missing SHA
		"not a valid object name",      // missing SHA
		"could not find remote branch", // older git
		"no such remote ref",
	}
	networkPatterns = []string{
		"could not resolve host",
		"could not resolve hostname",
		"failed to connect",
		"connection refused",
		"connection timed out",
		"operation timed out",
		"timed out",
		"network is unreachable",
		"no route to host",
		"connection reset",
		"connection closed by",
		"temporary failure in name resolution",
		"name or service not known",
		"ssl_connect",
		"gnutls_handshake",
		"unable to access",
	}
)

// classifyGit classifies git stderr. A timeout is a network failure.
func classifyGit(stderr string, timedOut bool) failureKind {
	if timedOut {
		return failNetwork
	}
	s := strings.ToLower(stderr)
	for _, p := range authPatterns {
		if strings.Contains(s, p) {
			return failAuth
		}
	}
	for _, p := range refPatterns {
		if strings.Contains(s, p) {
			return failRef
		}
	}
	for _, p := range networkPatterns {
		if strings.Contains(s, p) {
			return failNetwork
		}
	}
	return failOther
}

var gitVersionRe = regexp.MustCompile(`git version (\d+)\.(\d+)(?:\.(\d+))?`)

// parseGitVersion parses `git version` output.
func parseGitVersion(out string) ([3]int, bool) {
	m := gitVersionRe.FindStringSubmatch(out)
	if m == nil {
		return [3]int{}, false
	}
	var v [3]int
	for i := 0; i < 3; i++ {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		v[i] = n
	}
	return v, true
}

func versionLess(a, b [3]int) bool {
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}
