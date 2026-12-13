// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"errors"
	"fmt"
)

// Exit codes of `dkctl config sync` (spec 6.2.2 table) and related
// commands.
const (
	ExitGeneric    = 1
	ExitNoRepo     = 2 // only for an empty repo (spec 10.1); argument errors exit 1
	ExitNetwork    = 10
	ExitAuth       = 11
	ExitRefMissing = 12
	ExitValidation = 13
	ExitSignature  = 14
)

// ExitCoder is implemented by errors that carry a process exit code.
type ExitCoder interface {
	error
	ExitCode() int
}

// Error is a user-facing error with an exit code.
type Error struct {
	Code int
	Msg  string
	Err  error
}

func (e *Error) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "표준 설정 오류"
}

// ExitCode returns the process exit code for the error.
func (e *Error) ExitCode() int {
	if e.Code == 0 {
		return ExitGeneric
	}
	return e.Code
}

// Unwrap returns the underlying error.
func (e *Error) Unwrap() error { return e.Err }

func newError(code int, err error, format string, args ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...), Err: err}
}

// ExitCodeOf returns the exit code carried by err (1 when it carries none,
// 0 for nil).
func ExitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var ec ExitCoder
	if errors.As(err, &ec) {
		return ec.ExitCode()
	}
	return ExitGeneric
}

// ErrNotSynced means the standard configuration was never synced (6.2.5).
var ErrNotSynced = &Error{Code: ExitGeneric, Msg: "표준 설정이 아직 동기화되지 않았습니다. 'dkctl config sync'를 실행하세요."}

// ErrStateTooNew means state.json was written by a newer dkctl (5.5.1).
var ErrStateTooNew = &Error{Code: ExitGeneric, Msg: "표준 설정 상태 파일이 더 새로운 dkctl로 만들어졌습니다. 'dkctl config sync'로 다시 동기화하세요."}

// ErrLocked means the standard lock could not be acquired in time.
var ErrLocked = errors.New("표준 설정 잠금을 얻지 못했습니다")

// keptSuffix is appended to every sync failure message (6.2.2).
func keptSuffix(prevCommit string) string {
	if prevCommit == "" {
		return "기존 설정 없음"
	}
	return "기존 설정 유지: " + short(prevCommit)
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

// interruptedError is returned when the user interrupted the command
// (Ctrl-C, SIGTERM) while git or a lock wait was running.
func interruptedError(err error) error {
	return newError(ExitGeneric, err, "표준 설정 동기화가 중단되었습니다.")
}
