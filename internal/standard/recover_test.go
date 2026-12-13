// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestRecoverCurrentMissing(t *testing.T) {
	p := newHome(t)
	installFixture(t, p, "c1")
	old := filepath.Join(p.StandardDir(), ".old-100")
	if err := os.Rename(p.StandardCurrent(), old); err != nil {
		t.Fatal(err)
	}
	older := filepath.Join(p.StandardDir(), ".old-50")
	writeFile(t, filepath.Join(older, "x"), "x")
	var buf strings.Builder
	if err := Recover(p, &buf); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(p.StandardCurrent(), "clusters.yaml")) || exists(old) {
		t.Fatal("newest .old-* not restored")
	}
	if !strings.Contains(buf.String(), "복구") {
		t.Errorf("stderr: %q", buf.String())
	}
	// Second run: current matches state → leftover .old-50 removed.
	if err := Recover(p, &buf); err != nil {
		t.Fatal(err)
	}
	if exists(older) {
		t.Error("stale .old-* kept although current matches state")
	}
}

func TestRecoverLeftoverOldAfterSuccess(t *testing.T) {
	p := newHome(t)
	installFixture(t, p, "c1")
	old := filepath.Join(p.StandardDir(), ".old-100")
	writeFile(t, filepath.Join(old, "clusters.yaml"), "previous")
	var buf strings.Builder
	if err := Recover(p, &buf); err != nil {
		t.Fatal(err)
	}
	if exists(old) || !exists(filepath.Join(p.StandardCurrent(), "clusters.yaml")) {
		t.Fatal(".old-* must be removed and current kept")
	}
	if buf.Len() != 0 {
		t.Errorf("silent cleanup expected, got %q", buf.String())
	}
}

func TestRecoverMismatchRestoresOld(t *testing.T) {
	p := newHome(t)
	installFixture(t, p, "c1")
	old := filepath.Join(p.StandardDir(), ".old-100")
	if err := os.Rename(p.StandardCurrent(), old); err != nil {
		t.Fatal(err)
	}
	// A new, not yet recorded current/ (sync died during apply).
	writeFile(t, filepath.Join(p.StandardCurrent(), "clusters.yaml"), "new")
	var buf strings.Builder
	if err := Recover(p, &buf); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(p.StandardCurrent(), "clusters.yaml"))
	if string(data) == "new" || exists(old) {
		t.Fatal("old content not restored")
	}
	if !strings.Contains(buf.String(), "dkctl config apply") {
		t.Errorf("must advise apply: %q", buf.String())
	}
}

// TestRecoverStaging checks that recovery, which holds standard/.lock,
// removes every staging and verify leftover whatever its age: only a sync
// holding the lock creates them, so they belong to a sync that died.
func TestRecoverStaging(t *testing.T) {
	p := newHome(t)
	installFixture(t, p, "c1")
	stale := filepath.Join(p.StandardDir(), ".staging-stale")
	fresh := filepath.Join(p.StandardDir(), ".staging-fresh")
	verify := filepath.Join(p.StandardDir(), ".verify-123")
	writeFile(t, filepath.Join(stale, "f"), "x")
	writeFile(t, filepath.Join(fresh, ".git", "f"), "x")
	writeFile(t, filepath.Join(verify, "allowed_signers"), "x")
	past := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(stale, past, past); err != nil {
		t.Fatal(err)
	}
	if err := Recover(p, os.Stderr); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{stale, fresh, verify} {
		if exists(d) {
			t.Errorf("%s kept", filepath.Base(d))
		}
	}
	if !exists(filepath.Join(p.StandardCurrent(), "clusters.yaml")) {
		t.Error("current/ touched")
	}
}

// TestRecoverStagingKeptWhileLocked checks that a staging directory of a
// running sync (lock held by it) is left alone.
func TestRecoverStagingKeptWhileLocked(t *testing.T) {
	p := newHome(t)
	installFixture(t, p, "c1")
	fresh := filepath.Join(p.StandardDir(), ".staging-running")
	writeFile(t, filepath.Join(fresh, "f"), "x")
	l, err := Lock(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Unlock()
	if err := Recover(p, os.Stderr); err != nil {
		t.Fatal(err)
	}
	if !exists(fresh) {
		t.Error("staging of a running sync removed")
	}
}

func TestRecoverSkipsWhenLocked(t *testing.T) {
	p := newHome(t)
	installFixture(t, p, "c1")
	if err := os.Rename(p.StandardCurrent(), filepath.Join(p.StandardDir(), ".old-1")); err != nil {
		t.Fatal(err)
	}
	l, err := Lock(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := Recover(p, os.Stderr); err != nil {
		t.Fatal(err)
	}
	if exists(p.StandardCurrent()) {
		t.Fatal("Recover must not act while the lock is held")
	}
	l.Unlock()
	if _, err := Lock(p, 50*time.Millisecond); err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
}

func TestLockTimeout(t *testing.T) {
	p := newHome(t)
	l, err := Lock(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Unlock()
	_, err = Lock(p, 100*time.Millisecond)
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("got %v", err)
	}
	if e := lockError(err, true); !strings.Contains(e.Error(), "다른 sync가 진행 중") {
		t.Errorf("sync message: %v", e)
	}
	if e := LockError(err); e.Error() != "다른 dkctl 작업(sync/apply)이 진행 중입니다. 잠시 후 다시 실행하세요." {
		t.Errorf("apply message: %v", e)
	}
}

func TestLockNotify(t *testing.T) {
	p := newHome(t)
	var b strings.Builder
	l, err := LockNotify(p, time.Second, &b)
	if err != nil || b.Len() != 0 {
		t.Fatalf("free lock: %v, stderr %q", err, b.String())
	}
	done := make(chan struct{})
	go func() {
		time.Sleep(200 * time.Millisecond)
		l.Unlock()
		close(done)
	}()
	l2, err := LockNotify(p, 5*time.Second, &b)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	l2.Unlock()
	<-done
	if b.String() != "다른 dkctl 작업(sync/apply)이 끝나기를 기다리는 중입니다(최대 5초)…\n" {
		t.Errorf("notice: %q", b.String())
	}

	held, err := Lock(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Unlock()
	if _, err := LockNotify(p, 100*time.Millisecond, io.Discard); !errors.Is(err, ErrLocked) {
		t.Errorf("timeout: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = lockNotify(ctx, p, 5*time.Second, io.Discard)
	if !errors.Is(err, context.Canceled) || lockError(err, true).Error() != "표준 설정 동기화가 중단되었습니다." {
		t.Errorf("canceled: %v", err)
	}
}

// TestLockRefusesSymlink checks that standard/.lock is never followed
// through a symbolic link: the lock library would create the target
// outside the dkctl home.
func TestLockRefusesSymlink(t *testing.T) {
	p := newHome(t)
	if err := os.MkdirAll(p.StandardDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "outside", "stdlock")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.StandardLock()); err != nil {
		t.Skipf("symlink: %v", err)
	}
	l, err := Lock(p, 0)
	if err == nil {
		l.Unlock()
		t.Fatal("locked through a symlink")
	}
	if !errors.Is(err, ErrLockFileNotRegular) || !strings.Contains(err.Error(), "잠금 파일이 일반 파일이 아닙니다") || !strings.Contains(LockError(err).Error(), p.StandardLock()) {
		t.Errorf("error: %v", err)
	}
	if exists(target) {
		t.Error("symlink target created outside the dkctl home")
	}
	// Recovery reports it instead of silently skipping.
	if err := Recover(p, io.Discard); err == nil || !strings.Contains(err.Error(), "일반 파일이 아닙니다") {
		t.Errorf("recover: %v", err)
	}
	// A regular lock file left by an earlier run is reused.
	if err := os.Remove(p.StandardLock()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.StandardLock(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l, err = Lock(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	l.Unlock()
}

func TestSortOlds(t *testing.T) {
	names := []string{".old-200", ".old-x", ".old-1000", ".old-30"}
	sortOlds(names)
	if strings.Join(names, ",") != ".old-x,.old-30,.old-200,.old-1000" {
		t.Errorf("%v", names)
	}
}
