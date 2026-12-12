// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package fsutil provides atomic file writes, retrying renames, directory
// swaps and file locks.
package fsutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/gofrs/flock"
)

// Rename retry policy on Windows (antivirus or another process may hold the
// file briefly).
const (
	renameRetries  = 10
	renameInterval = 200 * time.Millisecond
)

// RenameFunc is the low-level rename used by Rename. Tests may replace it to
// inject failures.
var RenameFunc = os.Rename

// Rename renames oldpath to newpath. On Windows it retries up to 10 times,
// 200ms apart.
func Rename(oldpath, newpath string) error {
	err := RenameFunc(oldpath, newpath)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	for i := 1; i < renameRetries; i++ {
		time.Sleep(renameInterval)
		if err = RenameFunc(oldpath, newpath); err == nil {
			return nil
		}
	}
	return err
}

// EnsureDir creates dir (and parents) with 0700 permissions.
func EnsureDir(dir string) error {
	return os.MkdirAll(dir, 0o700)
}

// WriteFileAtomic writes data to path through a temporary file in the same
// directory, fsync and rename. The parent directory is created with 0700.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := EnsureDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() { _ = os.Remove(tmp) }
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		cleanup()
		return err
	}
	if err := Rename(tmp, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// WriteFileAtomicIfChanged writes like WriteFileAtomic but skips the write
// when the existing file already has identical content. It reports whether a
// write happened.
func WriteFileAtomicIfChanged(path string, data []byte, perm os.FileMode) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	return true, WriteFileAtomic(path, data, perm)
}

// SwapDir replaces dst with src. If dst exists it is first renamed to
// backup. If the second rename fails, backup is renamed back to dst.
// On success the caller owns backup (and is responsible for removing it).
func SwapDir(dst, src, backup string) (hadOld bool, err error) {
	if _, statErr := os.Lstat(dst); statErr == nil {
		if err := Rename(dst, backup); err != nil {
			return false, fmt.Errorf("기존 디렉터리 이동 실패: %w", err)
		}
		hadOld = true
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return false, statErr
	}
	if err := Rename(src, dst); err != nil {
		if hadOld {
			if rerr := Rename(backup, dst); rerr != nil {
				return hadOld, fmt.Errorf("새 디렉터리 이동 실패: %w (복원도 실패: %w)", err, rerr)
			}
		}
		return hadOld, fmt.Errorf("새 디렉터리 이동 실패: %w", err)
	}
	return hadOld, nil
}

// ErrLockTimeout is returned when a lock could not be acquired in time.
var ErrLockTimeout = errors.New("잠금 대기 시간 초과")

// Lock is an acquired file lock.
type Lock struct {
	fl *flock.Flock
}

// Unlock releases the lock. It is safe to call on nil.
func (l *Lock) Unlock() {
	if l == nil || l.fl == nil {
		return
	}
	_ = l.fl.Unlock()
}

// AcquireLock takes an exclusive lock on path, waiting up to timeout.
// A zero timeout means try once without waiting.
func AcquireLock(path string, timeout time.Duration) (*Lock, error) {
	if err := EnsureDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	fl := flock.New(path, flock.SetPermissions(0o600))
	if timeout <= 0 {
		ok, err := fl.TryLock()
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrLockTimeout
		}
		return &Lock{fl: fl}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ok, err := fl.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, ErrLockTimeout
		}
		return nil, err
	}
	if !ok {
		return nil, ErrLockTimeout
	}
	return &Lock{fl: fl}, nil
}
