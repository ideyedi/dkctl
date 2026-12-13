// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/logx"
)

// DefaultLockWait is how long sync, apply, use and tui auto-apply wait for
// standard/.lock (6.2.6).
const DefaultLockWait = 30 * time.Second

// Directory name prefixes inside standard/.
const (
	stagingPrefix = ".staging-"
	verifyPrefix  = ".verify-"
	oldPrefix     = ".old-"
)

// lockPollInterval is how often LockNotify retries a busy lock.
const lockPollInterval = 50 * time.Millisecond

// nowFunc is the clock (replaced in tests).
var nowFunc = time.Now

// ErrLockFileNotRegular is returned (wrapped, with the path) when
// standard/.lock is a symbolic link or another non-regular file.
var ErrLockFileNotRegular = errors.New("잠금 파일이 일반 파일이 아닙니다(심볼릭 링크 등)")

// Lock acquires standard/.lock, waiting up to wait (0 = try once). A
// timeout is reported as ErrLocked.
func Lock(p home.Paths, wait time.Duration) (*fsutil.Lock, error) {
	if err := prepareLockFile(p.StandardLock()); err != nil {
		return nil, err
	}
	l, err := fsutil.AcquireLock(p.StandardLock(), wait)
	if errors.Is(err, fsutil.ErrLockTimeout) {
		return nil, ErrLocked
	}
	return l, err
}

// prepareLockFile creates the lock file exclusively, or checks that the
// existing one is a regular file: the lock library opens it with O_CREATE,
// which follows a symbolic link and would create or lock a file outside
// the dkctl home.
func prepareLockFile(path string) error {
	if err := fsutil.EnsureDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, home.FilePerm) //nolint:gosec // G304: path is inside the dkctl home
	if err == nil {
		return f.Close()
	}
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s. 이 파일을 지운 뒤 다시 실행하세요", ErrLockFileNotRegular, path)
	}
	return nil
}

// LockNotify is Lock for interactive commands: it tries the lock once and,
// when another process holds it, writes a waiting notice to stderr before
// waiting up to wait.
func LockNotify(p home.Paths, wait time.Duration, stderr io.Writer) (*fsutil.Lock, error) {
	return lockNotify(context.Background(), p, wait, stderr)
}

// lockNotify is LockNotify that also gives up when ctx is done (Ctrl-C
// while waiting); it then returns ctx's error.
func lockNotify(ctx context.Context, p home.Paths, wait time.Duration, stderr io.Writer) (*fsutil.Lock, error) {
	l, err := Lock(p, 0)
	if !errors.Is(err, ErrLocked) || wait <= 0 {
		return l, err
	}
	if stderr != nil {
		fmt.Fprintf(stderr, "다른 dkctl 작업(sync/apply)이 끝나기를 기다리는 중입니다(최대 %d초)…\n", int(wait.Round(time.Second)/time.Second))
	}
	start := time.Now()
	logx.Info("waiting for the standard lock", "path", p.StandardLock(), "max", wait)
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(lockPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			logx.Info("standard lock wait timed out", "waited", time.Since(start).Round(time.Millisecond))
			return nil, ErrLocked
		case <-tick.C:
			l, err := Lock(p, 0)
			if errors.Is(err, ErrLocked) {
				continue
			}
			logx.Info("standard lock acquired", "waited", time.Since(start).Round(time.Millisecond))
			return l, err
		}
	}
}

// LockError turns a Lock or LockNotify failure of a command other than
// sync (apply, use, tui auto-apply) into its user-facing error.
func LockError(err error) error { return lockError(err, false) }

// lockError turns a Lock failure into the user-facing error of cmd.
func lockError(err error, sync bool) error {
	if errors.Is(err, context.Canceled) {
		return interruptedError(err)
	}
	if errors.Is(err, ErrLocked) {
		if sync {
			return &Error{Code: ExitGeneric, Msg: "다른 sync가 진행 중입니다. 잠시 후 다시 실행하세요.", Err: err}
		}
		return &Error{Code: ExitGeneric, Msg: "다른 dkctl 작업(sync/apply)이 진행 중입니다. 잠시 후 다시 실행하세요.", Err: err}
	}
	return fmt.Errorf("표준 설정 잠금 실패: %w", err)
}

// Recover implements the start-up recovery of 6.2.6. It tries the
// standard lock without waiting and does nothing if another process holds
// it. Messages go to stderr.
func Recover(p home.Paths, stderr io.Writer) error {
	if _, err := os.Stat(p.StandardDir()); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	l, err := Lock(p, 0)
	if err != nil {
		if errors.Is(err, ErrLocked) {
			return nil
		}
		return err
	}
	defer l.Unlock()
	return recoverLocked(p, stderr)
}

// recoverLocked runs with standard/.lock held, so every .staging-* and
// .verify-* directory belongs to a sync that died (Ctrl-C, kill, crash):
// they are removed whatever their age (6.2.6 asks for those older than
// 24 hours; removing the younger ones too is safe under the lock).
func recoverLocked(p home.Paths, stderr io.Writer) error {
	dir := p.StandardDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var olds []string
	var errs []error
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasPrefix(name, oldPrefix) && e.IsDir():
			olds = append(olds, name)
		case strings.HasPrefix(name, stagingPrefix), strings.HasPrefix(name, verifyPrefix):
			if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if len(olds) == 0 {
		return errors.Join(errs...)
	}
	sortOlds(olds)
	newest := filepath.Join(dir, olds[len(olds)-1])
	current := p.StandardCurrent()

	_, statErr := os.Lstat(current)
	switch {
	case errors.Is(statErr, os.ErrNotExist):
		// Sync died between its two renames.
		if err := fsutil.Rename(newest, current); err != nil {
			return errors.Join(append(errs, fmt.Errorf("이전 표준 설정 복구 실패: %w", err))...)
		}
		fmt.Fprintln(stderr, "중단된 sync를 복구했습니다: 이전 표준 설정을 되돌렸습니다.")
	case statErr != nil:
		return errors.Join(append(errs, statErr)...)
	default:
		st, err := LoadState(p)
		if errors.Is(err, ErrStateTooNew) {
			return errors.Join(append(errs, err)...)
		}
		var want map[string]string
		if err == nil {
			want = st.Files
		}
		got, merr := buildManifest(current)
		if merr == nil && want != nil && len(diffManifests(want, got)) == 0 {
			// Sync succeeded but died before removing .old-*.
			for _, o := range olds {
				if err := os.RemoveAll(filepath.Join(dir, o)); err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		}
		// current/ does not match state.json: the swap happened but the
		// sync did not finish. Go back to the previous content.
		if err := os.RemoveAll(current); err != nil {
			return errors.Join(append(errs, err)...)
		}
		if err := fsutil.Rename(newest, current); err != nil {
			return errors.Join(append(errs, fmt.Errorf("이전 표준 설정 복구 실패: %w", err))...)
		}
		fmt.Fprintln(stderr, "중단된 sync를 복구했습니다: 이전 표준 설정을 되돌렸습니다. 'dkctl config apply'를 실행하세요.")
	}
	return errors.Join(errs...)
}

// sortOlds orders .old-<unix-ts> names by timestamp (unparsable names
// first, then lexically).
func sortOlds(names []string) {
	ts := func(n string) int64 {
		v, err := strconv.ParseInt(strings.TrimPrefix(n, oldPrefix), 10, 64)
		if err != nil {
			return -1
		}
		return v
	}
	sort.SliceStable(names, func(i, j int) bool {
		a, b := ts(names[i]), ts(names[j])
		if a != b {
			return a < b
		}
		return names[i] < names[j]
	})
}
