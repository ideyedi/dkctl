// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// mfaTimeout bounds the wait for the MFA code.
const mfaTimeout = 120 * time.Second

// errMFANonInteractive is returned by the MFA token provider when no
// interactive terminal is available.
var errMFANonInteractive = errors.New("mfa input not possible: non-interactive")

// prompter is the MFA token provider. It writes the prompt to stderr (never
// stdout, which carries the ExecCredential) and reads one line from stdin.
// stscreds.StdinTokenProvider must not be used because it prompts on stdout.
type prompter struct {
	stdin       io.Reader
	stderr      io.Writer
	interactive func() bool
	serial      string
	timeout     time.Duration
}

// Token implements stscreds.AssumeRoleOptions.TokenProvider.
func (p *prompter) Token() (string, error) {
	if !p.interactive() {
		return "", errMFANonInteractive
	}
	fmt.Fprintf(p.stderr, "MFA 코드 입력 (%s): ", p.serial)
	type result struct {
		s   string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		s, err := bufio.NewReader(p.stdin).ReadString('\n')
		ch <- result{s, err}
	}()
	timeout := p.timeout
	if timeout <= 0 {
		timeout = mfaTimeout
	}
	select {
	case r := <-ch:
		code := strings.TrimSpace(r.s)
		if code == "" {
			if r.err != nil {
				return "", fmt.Errorf("MFA 코드를 읽을 수 없습니다: %w", r.err)
			}
			return "", errors.New("MFA 코드가 비어 있습니다")
		}
		return code, nil
	case <-time.After(timeout):
		fmt.Fprintln(p.stderr)
		return "", fmt.Errorf("MFA 코드 입력 시간(%s)이 초과되었습니다", timeout)
	}
}
