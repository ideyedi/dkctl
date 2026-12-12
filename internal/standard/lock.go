// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
)

// DefaultLockWait is how long sync, apply, use and tui auto-apply wait for
// standard/.lock (6.2.6).
const DefaultLockWait = 30 * time.Second

// Directory name prefixes inside standard/.
const (
	stagingPrefix = ".staging-"
	oldPrefix     = ".old-"
)

// stagingMaxAge is the age after which Recover removes a .staging-* dir.
const stagingMaxAge = 24 * time.Hour

// nowFunc is the clock (replaced in tests).
var nowFunc = time.Now

// Lock acquires standard/.lock, waiting up to wait (0 = try once). A
// timeout is reported as ErrLocked.
func Lock(p home.Paths, wait time.Duration) (*fsutil.Lock, error) {
	l, err := fsutil.AcquireLock(p.StandardLock(), wait)
	if errors.Is(err, fsutil.ErrLockTimeout) {
		return nil, ErrLocked
	}
	return l, err
}

// lockError turns a Lock failure into the user-facing error of cmd.
func lockError(err error, sync bool) error {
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
		case strings.HasPrefix(name, stagingPrefix):
			info, err := e.Info()
			if err != nil {
				continue
			}
			if nowFunc().Sub(info.ModTime()) > stagingMaxAge {
				if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
					errs = append(errs, err)
				}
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
