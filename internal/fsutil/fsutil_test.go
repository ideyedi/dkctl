// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "f.txt")
	if err := WriteFileAtomic(p, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(p, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "two" {
		t.Fatalf("content %q", b)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("perm %v", st.Mode().Perm())
		}
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Fatalf("leftover temp files: %v", ents)
	}
	changed, err := WriteFileAtomicIfChanged(p, []byte("two"), 0o600)
	if err != nil || changed {
		t.Fatalf("expected no write, changed=%v err=%v", changed, err)
	}
}

func TestWriteFileAtomicRenameFailureCleansUp(t *testing.T) {
	dir := t.TempDir()
	orig := RenameFunc
	t.Cleanup(func() { RenameFunc = orig })
	RenameFunc = func(string, string) error { return errors.New("boom") }
	if err := WriteFileAtomic(filepath.Join(dir, "f"), []byte("x"), 0o600); err == nil {
		t.Fatal("expected error")
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 0 {
		t.Fatalf("leftover: %v", ents)
	}
}

func TestSwapDir(t *testing.T) {
	dir := t.TempDir()
	cur, stg, old := filepath.Join(dir, "current"), filepath.Join(dir, "staging"), filepath.Join(dir, ".old-1")
	must(t, os.MkdirAll(cur, 0o700))
	must(t, os.WriteFile(filepath.Join(cur, "v"), []byte("old"), 0o600))
	must(t, os.MkdirAll(stg, 0o700))
	must(t, os.WriteFile(filepath.Join(stg, "v"), []byte("new"), 0o600))
	had, err := SwapDir(cur, stg, old)
	if err != nil || !had {
		t.Fatalf("swap: had=%v err=%v", had, err)
	}
	b, _ := os.ReadFile(filepath.Join(cur, "v"))
	if string(b) != "new" {
		t.Fatalf("current=%q", b)
	}
	b, _ = os.ReadFile(filepath.Join(old, "v"))
	if string(b) != "old" {
		t.Fatalf("old=%q", b)
	}
}

func TestSwapDirRollbackOnSecondRename(t *testing.T) {
	dir := t.TempDir()
	cur, stg, old := filepath.Join(dir, "current"), filepath.Join(dir, "staging"), filepath.Join(dir, ".old-1")
	must(t, os.MkdirAll(cur, 0o700))
	must(t, os.WriteFile(filepath.Join(cur, "v"), []byte("old"), 0o600))
	must(t, os.MkdirAll(stg, 0o700))
	orig := RenameFunc
	t.Cleanup(func() { RenameFunc = orig })
	RenameFunc = func(a, b string) error {
		if a == stg {
			return errors.New("injected")
		}
		return orig(a, b)
	}
	if _, err := SwapDir(cur, stg, old); err == nil {
		t.Fatal("expected error")
	}
	b, err := os.ReadFile(filepath.Join(cur, "v"))
	if err != nil || string(b) != "old" {
		t.Fatalf("current not restored: %q %v", b, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("backup should be gone: %v", err)
	}
}

func TestLockTimeout(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".lock")
	l1, err := AcquireLock(p, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer l1.Unlock()
	if _, err := AcquireLock(p, 0); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("expected timeout, got %v", err)
	}
	start := time.Now()
	if _, err := AcquireLock(p, 200*time.Millisecond); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("expected timeout, got %v", err)
	}
	if time.Since(start) < 150*time.Millisecond {
		t.Fatal("did not wait")
	}
	l1.Unlock()
	l2, err := AcquireLock(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	l2.Unlock()
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
