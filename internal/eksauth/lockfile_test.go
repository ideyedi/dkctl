// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ideyedi/dkctl/internal/eksauth/fakests"
	"github.com/ideyedi/dkctl/internal/fsutil"
)

// symlinkOutside replaces path with a symlink to a not yet existing file
// outside the dkctl home and returns that target.
func symlinkOutside(t *testing.T, path string) string {
	t.Helper()
	target := filepath.Join(t.TempDir(), "evil.lock")
	_ = os.Remove(path)
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlink: %v", err)
	}
	return target
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s was created through a link (err=%v)", path, err)
	}
}

func TestPrepareLockFile(t *testing.T) {
	dir := t.TempDir()
	// Missing: created as a regular owner-only file.
	fresh := filepath.Join(dir, "a.lock")
	if err := prepareLockFile(fresh); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(fresh); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("lock file not created: %v", err)
	}
	// Existing regular file: accepted.
	if err := prepareLockFile(fresh); err != nil {
		t.Fatal(err)
	}
	// Dangling symlink: refused, the target is not created.
	link := filepath.Join(dir, "b.lock")
	target := symlinkOutside(t, link)
	if err := prepareLockFile(link); !errors.Is(err, errNotRegularLock) || !strings.Contains(err.Error(), link) {
		t.Fatalf("symlink: %v", err)
	}
	mustNotExist(t, target)
	// Symlink to an existing regular file: refused too.
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := prepareLockFile(link); !errors.Is(err, errNotRegularLock) {
		t.Fatalf("symlink to a file: %v", err)
	}
	// Directory: refused.
	d := filepath.Join(dir, "c.lock")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := prepareLockFile(d); !errors.Is(err, errNotRegularLock) {
		t.Fatalf("directory: %v", err)
	}
}

// A symlinked token lock file is never opened (flock would create its
// target outside the dkctl home); the token is still issued, with one
// Korean warning naming the link.
func TestTokenLockSymlinkRefused(t *testing.T) {
	p := isolate(t)
	var stderr bytes.Buffer
	iss := newIssuer(p, &stderr)
	req := Request{EKSName: testEKSName, Region: testRegion, Profile: "static"}
	if _, err := iss.Token(context.Background(), req); err != nil { // creates the cache dirs
		t.Fatal(err)
	}
	tp := TokenCachePath(p, req.Profile, req.EKSName, req.Region)
	if err := os.Remove(tp); err != nil {
		t.Fatal(err)
	}
	target := symlinkOutside(t, tp+".lock")
	stderr.Reset()
	iss = newIssuer(p, &stderr)
	if _, err := iss.Token(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, target)
	want := "경고: 잠금 파일이 일반 파일이 아니라 사용하지 않습니다(심볼릭 링크 등): " + tp + ".lock. 'dkctl cache clear'를 실행하거나 이 항목을 직접 지우세요\n"
	if stderr.String() != want {
		t.Fatalf("stderr %q, want %q", stderr.String(), want)
	}
	if fi, err := os.Lstat(tp + ".lock"); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link must be left for the user: %v", err)
	}
}

// A symlinked MFA lock file in cache/aws is refused the same way: the code
// is asked and the role assumed, but nothing is created through the link.
func TestMFALockSymlinkRefused(t *testing.T) {
	p := isolate(t)
	srv := fakests.New()
	defer srv.Close()
	t.Setenv("AWS_ENDPOINT_URL_STS", srv.URL)
	for _, d := range []string{p.EKSCacheDir(), p.AWSCacheDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(p.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p.CacheDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	lp := mfaLockPath(p, "role-mfa")
	target := symlinkOutside(t, lp)
	var stderr bytes.Buffer
	iss := newIssuer(p, &stderr)
	iss.IsTerminal = func() bool { return true }
	iss.Stdin = strings.NewReader("123456\n")
	if _, err := iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "role-mfa"}); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, target)
	if !strings.Contains(stderr.String(), "경고: 잠금 파일이 일반 파일이 아니라 사용하지 않습니다(심볼릭 링크 등): "+lp+".") {
		t.Fatalf("warning missing: %q", stderr.String())
	}
	if n := len(srv.AssumeRoleCalls()); n != 1 {
		t.Fatalf("AssumeRole calls %d", n)
	}
}

// Symlinks found where cache or lock files belong are removed as links
// and reported apart; they are not counted as removed cache files, and
// their targets are left alone.
func TestClearTargetsReportsSymlinks(t *testing.T) {
	p := isolate(t)
	req := Request{EKSName: testEKSName, Region: testRegion, Profile: "static"}
	tp := writeTokenCache(t, p, req, time.Now().Add(time.Hour), nil)
	elsewhere := filepath.Join(t.TempDir(), "tok.json")
	if err := os.Rename(tp, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, tp); err != nil {
		t.Skipf("symlink: %v", err)
	}
	lockTarget := filepath.Join(t.TempDir(), "evil.lock")
	if err := os.Symlink(lockTarget, tp+".lock"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.AWSCacheDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CredsCachePath(p, "static"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := ClearTargetsResult(p, []CacheTarget{{Profile: "static", EKSName: testEKSName, Region: testRegion}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Files != 1 {
		t.Fatalf("only the regular credentials file counts: %+v", r)
	}
	want := []string{tp + " -> " + elsewhere, tp + ".lock -> " + lockTarget}
	if strings.Join(r.Links, "\n") != strings.Join(want, "\n") {
		t.Fatalf("links %q, want %q", r.Links, want)
	}
	if _, err := os.Stat(elsewhere); err != nil {
		t.Fatal("link target removed")
	}
	mustNotExist(t, tp)
	mustNotExist(t, lockTarget)
	if n, err := ClearTargets(p, []CacheTarget{{Profile: "static", EKSName: testEKSName, Region: testRegion}}); n != 0 || err != nil {
		t.Fatalf("second clear: %d %v", n, err)
	}
}

// ClearTargets leaves regular lock files alone: removing one that another
// process holds (e.g. while it waits for MFA input) would let the next
// process lock a new inode and run alongside it.
func TestClearTargetsKeepsHeldLocks(t *testing.T) {
	p := isolate(t)
	req := Request{EKSName: testEKSName, Region: testRegion, Profile: "static"}
	tp := writeTokenCache(t, p, req, time.Now().Add(time.Hour), nil)
	if err := os.MkdirAll(p.AWSCacheDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	var held []*fsutil.Lock
	for _, lp := range []string{tp + ".lock", mfaLockPath(p, "static")} {
		if err := prepareLockFile(lp); err != nil {
			t.Fatal(err)
		}
		l, err := fsutil.AcquireLock(lp, 0)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, l)
	}
	defer func() {
		for _, l := range held {
			l.Unlock()
		}
	}()
	n, err := ClearTargets(p, []CacheTarget{{Profile: "static", EKSName: testEKSName, Region: testRegion}})
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	mustNotExist(t, tp)
	for _, lp := range []string{tp + ".lock", mfaLockPath(p, "static")} {
		if _, err := fsutil.AcquireLock(lp, 0); !errors.Is(err, fsutil.ErrLockTimeout) {
			t.Fatalf("%s: a second process got the lock while it is held (err %v)", lp, err)
		}
	}
}

// A non-regular entry other than a symlink (here a directory) is left
// alone and reported as an error, not counted.
func TestClearTargetsRefusesDirectory(t *testing.T) {
	p := isolate(t)
	tp := TokenCachePath(p, "static", testEKSName, testRegion)
	if err := os.MkdirAll(tp, 0o700); err != nil {
		t.Fatal(err)
	}
	r, err := ClearTargetsResult(p, []CacheTarget{{Profile: "static", EKSName: testEKSName, Region: testRegion}})
	if r.Files != 0 || err == nil || !strings.Contains(err.Error(), "일반 파일이 아니라 지우지 않았습니다: "+tp) {
		t.Fatalf("%+v %v", r, err)
	}
	if fi, err := os.Stat(tp); err != nil || !fi.IsDir() {
		t.Fatal("directory removed")
	}
}

func TestClearAllReportsSymlinks(t *testing.T) {
	p := isolate(t)
	req := Request{EKSName: testEKSName, Region: testRegion, Profile: "static"}
	tp := writeTokenCache(t, p, req, time.Now().Add(time.Hour), nil)
	elsewhere := filepath.Join(t.TempDir(), "tok.json")
	if err := os.WriteFile(elsewhere, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(p.EKSCacheDir(), "linked.json")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	r, err := ClearAllResult(p)
	if err != nil {
		t.Fatal(err)
	}
	if r.Files != 1 || len(r.Links) != 1 || r.Links[0] != link+" -> "+elsewhere {
		t.Fatalf("%+v", r)
	}
	mustNotExist(t, tp)
	if _, err := os.Stat(elsewhere); err != nil {
		t.Fatal("link target removed")
	}
}
