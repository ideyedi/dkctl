// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"
)

// mfaTimeout bounds the wait for the MFA code.
const mfaTimeout = 120 * time.Second

// errMFANonInteractive is returned by the MFA token provider when no
// interactive terminal is available.
var errMFANonInteractive = errors.New("mfa input not possible: non-interactive")

// mfaInputError is a failed MFA code input (empty, unreadable, timed out
// or interrupted). Its message is shown as is, without the SDK chain.
type mfaInputError struct {
	msg string
	err error
}

func (e *mfaInputError) Error() string { return e.msg }
func (e *mfaInputError) Unwrap() error { return e.err }

// prompter is the MFA token provider. It writes the prompt to stderr (never
// stdout, which carries the ExecCredential) and reads one line from stdin.
// stscreds.StdinTokenProvider must not be used because it prompts on stdout.
// On a terminal the code is read without echo, so it never lands on the
// screen or in the scrollback (12.4).
type prompter struct {
	stdin       io.Reader
	stderr      io.Writer
	interactive func() bool
	serial      string
	timeout     time.Duration
}

type promptResult struct {
	s   string
	err error
}

// Token implements stscreds.AssumeRoleOptions.TokenProvider.
func (p *prompter) Token() (string, error) {
	if !p.interactive() {
		return "", errMFANonInteractive
	}
	timeout := p.timeout
	if timeout <= 0 {
		timeout = mfaTimeout
	}
	var (
		interrupted <-chan os.Signal
		noEcho      bool
		once        sync.Once
		restoreTTY  = func() {}
	)
	restore := func() { once.Do(restoreTTY) }
	if f, ok := p.stdin.(*os.File); ok {
		// Catch ^C, Ctrl-\ (SIGQUIT), SIGTERM and SIGHUP before echo goes off
		// so no signal can leave the terminal silent (or dump goroutines
		// over it), and turn echo off before the prompt is shown so a code
		// typed right after it never reaches the screen.
		sig := make(chan os.Signal, 1)
		notifyPromptSignals(sig)
		if r, ok := disableEcho(f); ok {
			restoreTTY, noEcho, interrupted = r, true, sig
			defer signal.Stop(sig)
		} else {
			signal.Stop(sig)
		}
	}
	defer restore()
	fmt.Fprintf(p.stderr, "MFA 코드 입력 (%s): ", p.serial)
	ch := make(chan promptResult, 1)
	stdin := p.stdin
	go func() {
		// A 0-byte read (^D on an empty line, or a closed pipe) is io.EOF.
		s, err := bufio.NewReader(stdin).ReadString('\n')
		ch <- promptResult{s, err}
	}()
	select {
	case r := <-ch:
		restore()
		if noEcho || r.err != nil {
			// The Enter key was not echoed (or the input ended with ^D).
			fmt.Fprintln(p.stderr)
		}
		code := strings.TrimSpace(r.s)
		if code == "" {
			if r.err != nil {
				return "", &mfaInputError{msg: fmt.Sprintf("MFA 코드를 읽을 수 없습니다: %v", r.err), err: r.err}
			}
			return "", &mfaInputError{msg: "MFA 코드가 비어 있습니다. 다시 실행하세요."}
		}
		return code, nil
	case <-interrupted:
		restore()
		fmt.Fprintln(p.stderr)
		return "", &mfaInputError{msg: "MFA 코드를 읽을 수 없습니다: 입력이 취소되었습니다."}
	case <-time.After(timeout):
		restore()
		fmt.Fprintln(p.stderr)
		return "", &mfaInputError{msg: fmt.Sprintf("MFA 코드 입력 시간(%s)이 초과되었습니다. 다시 실행하세요.", timeout)}
	}
}

// notifyPromptSignals relays the promptSignals of this platform to ch,
// except those the process was started with ignored (nohup keeps SIGHUP
// ignored).
func notifyPromptSignals(ch chan<- os.Signal) {
	for _, s := range promptSignals {
		if !signal.Ignored(s) {
			signal.Notify(ch, s)
		}
	}
}
