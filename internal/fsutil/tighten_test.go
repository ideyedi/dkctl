// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package fsutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestTightenTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		if err := TightenTree(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		t.Skip("modes do not reflect ACLs on Windows; TightenTree is a no-op")
	}
	base := t.TempDir()
	root := filepath.Join(base, "cache")
	outside := filepath.Join(base, "outside")
	mk := func(path string, mode fs.FileMode, dir bool) {
		t.Helper()
		var err error
		if dir {
			err = os.MkdirAll(path, 0o700)
		} else {
			err = os.WriteFile(path, []byte("x"), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	mk(root, 0, true)
	mk(filepath.Join(root, "http"), 0, true)
	mk(filepath.Join(root, "discovery", "x_6443", "v1"), 0, true)
	mk(filepath.Join(root, "noread"), 0, true)
	mk(filepath.Join(root, "http", "a"), 0, false)
	mk(filepath.Join(root, "http", "b"), 0, false)
	mk(filepath.Join(root, "http", "exe"), 0, false)
	mk(filepath.Join(root, "http", "ro"), 0, false)
	mk(filepath.Join(root, "http", "ok"), 0, false)
	mk(filepath.Join(root, "http", "wo"), 0, false)
	mk(filepath.Join(root, "discovery", "x_6443", "v1", "serverresources.json"), 0, false)
	mk(filepath.Join(root, "noread", "f"), 0, false)
	mk(outside, 0, true)
	mk(filepath.Join(outside, "f"), 0, false)

	// Symbolic links inside the tree must be neither followed nor changed.
	if err := os.Symlink(filepath.Join(outside, "f"), filepath.Join(root, "http", "linkfile")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}

	modes := []struct {
		rel  string
		set  fs.FileMode
		want fs.FileMode
	}{
		// Deepest first so parents can still be entered while setting up.
		{"noread/f", 0o666, 0o600},
		{"http/a", 0o660, 0o600},
		{"http/b", 0o644, 0o600},
		{"http/exe", 0o755, 0o600},
		{"http/ro", 0o400, 0o400},
		{"http/ok", 0o600, 0o600},
		{"http/wo", 0o222, 0o600},
		{"discovery/x_6443/v1/serverresources.json", 0o660, 0o600},
		{"discovery/x_6443/v1", 0o750, 0o700},
		{"discovery/x_6443", 0o750, 0o700},
		{"discovery", 0o755, 0o700},
		{"http", 0o750, 0o700},
		{"noread", 0o300, 0o700},
		{".", 0o750, 0o700},
	}
	for _, m := range modes {
		if err := os.Chmod(filepath.Join(root, m.rel), m.set); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(outside, "f"), outside} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := TightenTree(root); err != nil {
		t.Fatalf("TightenTree: %v", err)
	}
	for _, m := range modes {
		st, err := os.Lstat(filepath.Join(root, m.rel))
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Mode().Perm(); got != m.want {
			t.Errorf("%s: mode %o, want %o", m.rel, got, m.want)
		}
	}
	for _, p := range []string{filepath.Join(outside, "f"), outside} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o755 {
			t.Errorf("%s was changed through a symbolic link: %o", p, st.Mode().Perm())
		}
	}

	// A root that is itself a link is not followed.
	link := filepath.Join(base, "rootlink")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := TightenTree(link); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(outside); st.Mode().Perm() != 0o755 {
		t.Errorf("root link was followed: %o", st.Mode().Perm())
	}

	// A missing root is not an error.
	if err := TightenTree(filepath.Join(base, "missing")); err != nil {
		t.Fatalf("missing root: %v", err)
	}
}

// TightenTreeStamped walks only directories that changed since the last
// complete walk, and still tightens every new entry.
func TestTightenTreeStamped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes do not reflect ACLs on Windows; TightenTreeStamped is a no-op")
	}
	if _, ok := dirStat(mustLstat(t, t.TempDir())); !ok {
		t.Skip("no inode or status-change time here: every call is a full walk")
	}
	base := t.TempDir()
	root := filepath.Join(base, "kube")
	stamp := filepath.Join(base, ".kube-tightened")
	deep := filepath.Join(root, "discovery", "host_443", "v1")
	http := filepath.Join(root, "http")
	allDirs := []string{".", "discovery", "discovery/host_443", "discovery/host_443/v1", "http"}
	for _, d := range []string{deep, http} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path string, mode fs.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	chmod := func(path string, mode fs.FileMode) {
		t.Helper()
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	mode := func(path string) fs.FileMode {
		t.Helper()
		return mustLstat(t, path).Mode().Perm()
	}
	walk := func() {
		t.Helper()
		if err := TightenTreeStamped(root, stamp); err != nil {
			t.Fatal(err)
		}
	}
	// stable waits until the file-system clock has moved past every change
	// made so far (only directories older than a walk's start are
	// recorded), walks, and checks that every directory was recorded.
	stable := func() {
		t.Helper()
		t0, err := fsNow(base)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; ; i++ {
			now, err := fsNow(base)
			if err != nil {
				t.Fatal(err)
			}
			if now.After(t0) {
				break
			}
			if i > 400 {
				t.Fatal("file-system clock does not advance")
			}
			time.Sleep(5 * time.Millisecond)
		}
		walk()
		fi := mustLstat(t, stamp)
		if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
			t.Fatalf("stamp mode %v", fi.Mode())
		}
		recs := readStamp(stamp)
		for _, d := range allDirs {
			if _, ok := recs[d]; !ok {
				t.Fatalf("%s not recorded in the stamp: %v", d, recs)
			}
		}
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

	// No stamp yet: a full walk (like TightenTree), then a stamp.
	write(filepath.Join(deep, "serverresources.json"), 0o660)
	write(filepath.Join(http, "a"), 0o644)
	chmod(deep, 0o750)
	walk()
	for p, want := range map[string]fs.FileMode{filepath.Join(deep, "serverresources.json"): 0o600, filepath.Join(http, "a"): 0o600, deep: 0o700} {
		if got := mode(p); got != want {
			t.Errorf("first walk: %s: %o want %o", p, got, want)
		}
	}
	mustLstat(t, stamp)
	// The probe file used for the file-system time is gone.
	if ents, _ := os.ReadDir(base); len(ents) != 2 {
		t.Fatalf("leftover files next to the stamp: %v", ents)
	}

	// Unchanged directories: their files are not looked at. A file whose
	// mode was changed in place (not something client-go does) is
	// therefore left alone; this shows the walk is incremental.
	stable()
	inPlace := filepath.Join(http, "a")
	chmod(inPlace, 0o644)
	walk()
	if got := mode(inPlace); got != 0o644 {
		t.Fatalf("file in an unchanged directory was checked: %o", got)
	}
	chmod(inPlace, 0o600)

	// New entries are tightened: a file replaced deep in the tree (only its
	// own directory changes, as with client-go's rename), a new directory
	// with a file, a directory moved in with old times, and a loose leftover
	// of an interrupted run.
	stable()
	write(filepath.Join(deep, "serverresources.json.tmp"), 0o660)
	if err := os.Rename(filepath.Join(deep, "serverresources.json.tmp"), filepath.Join(deep, "serverresources.json")); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(root, "discovery", "other_443")
	if err := os.Mkdir(newDir, 0o750); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(newDir, "f"), 0o660)
	chmod(newDir, 0o750)
	moved := filepath.Join(base, "moved")
	if err := os.MkdirAll(filepath.Join(moved, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(moved, "sub", "g"), 0o644)
	for _, p := range []string{filepath.Join(moved, "sub"), moved} { // 0700, old times
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(moved, filepath.Join(http, "moved")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(http, "b"), 0o660)
	walk()
	for p, want := range map[string]fs.FileMode{
		filepath.Join(deep, "serverresources.json"): 0o600,
		newDir:                                   0o700,
		filepath.Join(newDir, "f"):               0o600,
		filepath.Join(http, "b"):                 0o600,
		filepath.Join(http, "moved", "sub", "g"): 0o600,
	} {
		if got := mode(p); got != want {
			t.Errorf("incremental walk: %s: %o want %o", p, got, want)
		}
	}

	// A directory loosened in place is always fixed, and then its files
	// are checked as well.
	stable()
	chmod(inPlace, 0o640)
	chmod(http, 0o755)
	walk()
	if mode(http) != 0o700 || mode(inPlace) != 0o600 {
		t.Errorf("loosened directory: %o, file %o", mode(http), mode(inPlace))
	}

	// The clock stepped back: a directory changed afterwards has a time
	// older than the last walk (and the stamp file looks newer than
	// everything). Any difference from the record counts, not only a newer
	// time, so the new loose file is found.
	stable()
	write(filepath.Join(deep, "loose.json"), 0o660)
	if err := os.Chtimes(deep, old, old); err != nil {
		t.Fatal(err)
	}
	future := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(stamp, future, future); err != nil {
		t.Fatal(err)
	}
	walk()
	if got := mode(filepath.Join(deep, "loose.json")); got != 0o600 {
		t.Errorf("clock stepped back: loose.json %o, want 600", got)
	}

	// The root itself replaced by a tree moved in with old times and a
	// 0700 root (mv, rsync -a, tar x): the root is checked like any other
	// directory, so the new tree is read.
	stable()
	repl := filepath.Join(base, "old", "kube")
	if err := os.MkdirAll(filepath.Join(repl, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(repl, "x", "f"), 0o644)
	chmod(filepath.Join(repl, "x"), 0o755)
	for _, p := range []string{filepath.Join(repl, "x"), repl} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(repl, root); err != nil {
		t.Fatal(err)
	}
	walk()
	if mode(filepath.Join(root, "x")) != 0o700 || mode(filepath.Join(root, "x", "f")) != 0o600 {
		t.Errorf("replaced root: x %o, x/f %o", mode(filepath.Join(root, "x")), mode(filepath.Join(root, "x", "f")))
	}

	// Rebuild the usual layout for the rest.
	if err := os.RemoveAll(filepath.Join(root, "x")); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{deep, http} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(inPlace, 0o600)

	// A stamp that cannot be parsed means a full walk.
	stable()
	chmod(inPlace, 0o644)
	if err := os.WriteFile(stamp, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	walk()
	if mode(inPlace) != 0o600 {
		t.Errorf("unreadable stamp did not force a full walk: %o", mode(inPlace))
	}

	// A stamp that is a symbolic link is ignored (full walk) and replaced
	// by a regular file; the link target is not touched.
	stable()
	target := filepath.Join(t.TempDir(), "target")
	write(target, 0o644)
	if err := os.Remove(stamp); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, stamp); err != nil {
		t.Fatal(err)
	}
	chmod(inPlace, 0o644)
	walk()
	if mode(inPlace) != 0o600 {
		t.Errorf("symlinked stamp did not force a full walk: %o", mode(inPlace))
	}
	if fi := mustLstat(t, stamp); !fi.Mode().IsRegular() {
		t.Errorf("stamp not replaced by a regular file: %v", fi.Mode())
	}
	if fi, err := os.Stat(target); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("link target changed: %v %v", fi, err)
	}

	// A missing root is fine, with or without a stamp.
	if err := TightenTreeStamped(filepath.Join(base, "missing"), filepath.Join(base, "missing-stamp")); err != nil {
		t.Fatal(err)
	}
}

func mustLstat(t *testing.T, path string) fs.FileInfo {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}
