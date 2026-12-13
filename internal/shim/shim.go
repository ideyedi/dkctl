// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package shim manages the ~/.dkctl/bin/kubectl shim that points at the
// dkctl executable.
package shim

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
)

// Meta is the freshness record stored in ~/.dkctl/bin/.shim.json.
type Meta struct {
	FormatVersion int       `json:"formatVersion"`
	Source        string    `json:"source"`
	Size          int64     `json:"size"`
	ModTime       time.Time `json:"modTime"`
	Method        string    `json:"method"` // symlink | hardlink | copy
}

// StaleMessage is printed when a shim invocation detects an outdated shim.
const StaleMessage = "kubectl shim이 오래되었습니다. 'dkctl shim install'을 실행하세요."

// ExecutableFunc returns the dkctl executable path. Tests may replace it.
var ExecutableFunc = func() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(self)
}

func readMeta(p home.Paths) (*Meta, error) {
	b, err := os.ReadFile(p.ShimMeta())
	if err != nil {
		return nil, err
	}
	var m Meta
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func sourceMeta(src string) (Meta, error) {
	st, err := os.Stat(src)
	if err != nil {
		return Meta{}, err
	}
	return Meta{FormatVersion: 1, Source: src, Size: st.Size(), ModTime: st.ModTime().UTC()}, nil
}

func (m Meta) matches(o Meta) bool {
	return m.Source == o.Source && m.Size == o.Size && m.ModTime.Equal(o.ModTime)
}

// IsFresh reports whether the shim exists and matches the current
// executable.
func IsFresh(p home.Paths) (bool, error) {
	src, err := ExecutableFunc()
	if err != nil {
		return false, err
	}
	want, err := sourceMeta(src)
	if err != nil {
		return false, err
	}
	m, err := readMeta(p)
	if err != nil {
		return false, nil //nolint:nilerr // missing/corrupt meta means not fresh
	}
	if _, err := os.Lstat(p.ShimPath()); err != nil {
		return false, nil //nolint:nilerr // missing shim means not fresh
	}
	return m.matches(want), nil
}

// Ensure creates or refreshes the shim when it is missing or stale and
// returns its path.
func Ensure(p home.Paths) (string, error) {
	fresh, err := IsFresh(p)
	if err != nil {
		return "", err
	}
	if fresh {
		return p.ShimPath(), nil
	}
	return Install(p)
}

// Install (re)creates the shim unconditionally and returns its path.
func Install(p home.Paths) (string, error) {
	src, err := ExecutableFunc()
	if err != nil {
		return "", err
	}
	meta, err := sourceMeta(src)
	if err != nil {
		return "", err
	}
	if err := fsutil.EnsureDir(p.BinDir()); err != nil {
		return "", err
	}
	dst := p.ShimPath()
	tmp := filepath.Join(p.BinDir(), fmt.Sprintf(".%s.tmp-%d", home.ShimName(), os.Getpid()))
	_ = os.Remove(tmp)
	method, err := create(src, tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if runtime.GOOS == "windows" {
		// A running kubectl.exe cannot be replaced; removing first may fail
		// for the same reason, in which case the rename reports it.
		_ = os.Remove(dst)
	}
	if err := fsutil.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("kubectl shim 생성 실패: %w", err)
	}
	meta.Method = method
	b, _ := json.MarshalIndent(meta, "", "  ")
	if err := fsutil.WriteFileAtomic(p.ShimMeta(), b, home.FilePerm); err != nil {
		return "", err
	}
	return dst, nil
}

func create(src, dst string) (string, error) {
	if runtime.GOOS != "windows" {
		return "symlink", os.Symlink(src, dst)
	}
	// Windows: symlinks need admin rights or developer mode.
	if err := os.Link(src, dst); err == nil {
		return "hardlink", nil
	}
	return "copy", copyFile(src, dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o700) //nolint:gosec // the shim copy must be executable
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// Uninstall removes the shim and its metadata. removed reports whether
// either file existed and was deleted.
func Uninstall(p home.Paths) (removed bool, err error) {
	var errs []error
	for _, f := range []string{p.ShimPath(), p.ShimMeta()} {
		switch err := os.Remove(f); {
		case err == nil:
			removed = true
		case !errors.Is(err, os.ErrNotExist):
			errs = append(errs, err)
		}
	}
	return removed, errors.Join(errs...)
}

// OnPath reports whether dir is an entry of the PATH list pathEnv
// (compared after Clean; case-insensitively on Windows).
func OnPath(pathEnv, dir string) bool {
	want := filepath.Clean(dir)
	for _, d := range filepath.SplitList(pathEnv) {
		if d == "" {
			continue
		}
		got := filepath.Clean(d)
		if got == want || runtime.GOOS == "windows" && strings.EqualFold(got, want) {
			return true
		}
	}
	return false
}

// CheckStale is the cheap check run when invoked as kubectl through the
// shim: it reads .shim.json and stats the recorded source (two stats in
// total). It never rewrites anything. Missing or unreadable metadata is
// treated as "not stale".
func CheckStale(p home.Paths) bool {
	m, err := readMeta(p)
	if err != nil || m.Source == "" {
		return false
	}
	st, err := os.Stat(m.Source)
	if err != nil {
		return true
	}
	return st.Size() != m.Size || !st.ModTime().UTC().Equal(m.ModTime)
}
