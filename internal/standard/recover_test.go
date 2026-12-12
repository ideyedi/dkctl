// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"errors"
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

func TestRecoverStaging(t *testing.T) {
	p := newHome(t)
	installFixture(t, p, "c1")
	stale := filepath.Join(p.StandardDir(), ".staging-stale")
	fresh := filepath.Join(p.StandardDir(), ".staging-fresh")
	writeFile(t, filepath.Join(stale, "f"), "x")
	writeFile(t, filepath.Join(fresh, "f"), "x")
	past := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(stale, past, past); err != nil {
		t.Fatal(err)
	}
	if err := Recover(p, os.Stderr); err != nil {
		t.Fatal(err)
	}
	if exists(stale) || !exists(fresh) {
		t.Errorf("stale removed=%v fresh kept=%v", !exists(stale), exists(fresh))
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
}

func TestSortOlds(t *testing.T) {
	names := []string{".old-200", ".old-x", ".old-1000", ".old-30"}
	sortOlds(names)
	if strings.Join(names, ",") != ".old-x,.old-30,.old-200,.old-1000" {
		t.Errorf("%v", names)
	}
}
