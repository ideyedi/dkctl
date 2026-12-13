// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package shim

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/ideyedi/dkctl/internal/home"
)

// fakeExe points ExecutableFunc at a temporary "dkctl" file.
func fakeExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "dkctl")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if err := os.WriteFile(exe, []byte("binary-v1"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := ExecutableFunc
	ExecutableFunc = func() (string, error) { return exe, nil }
	t.Cleanup(func() { ExecutableFunc = old })
	return exe
}

func paths(t *testing.T) home.Paths {
	return home.Paths{Root: filepath.Join(t.TempDir(), "dk")}
}

// upgrade rewrites the source with different content and mtime.
func upgrade(t *testing.T, exe string) {
	t.Helper()
	if err := os.WriteFile(exe, []byte("binary-v2-longer"), 0o700); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(exe, future, future); err != nil {
		t.Fatal(err)
	}
}

func TestInstallCreatesShimAndMeta(t *testing.T) {
	exe := fakeExe(t)
	p := paths(t)
	got, err := Install(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != p.ShimPath() {
		t.Fatalf("path %q want %q", got, p.ShimPath())
	}
	if filepath.Base(got) != home.ShimName() {
		t.Fatalf("name %q", got)
	}
	b, err := os.ReadFile(got)
	if err != nil || string(b) != "binary-v1" {
		t.Fatalf("shim content %q err %v", b, err)
	}
	var m Meta
	mb, err := os.ReadFile(p.ShimMeta())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(mb, &m); err != nil {
		t.Fatal(err)
	}
	if m.Source != exe || m.Size != int64(len("binary-v1")) || m.FormatVersion != 1 {
		t.Fatalf("meta %+v", m)
	}
	if runtime.GOOS == "windows" {
		if m.Method != "hardlink" && m.Method != "copy" {
			t.Fatalf("method %q", m.Method)
		}
	} else {
		if m.Method != "symlink" {
			t.Fatalf("method %q", m.Method)
		}
		target, err := os.Readlink(got)
		if err != nil || target != exe {
			t.Fatalf("symlink -> %q err %v", target, err)
		}
		st, _ := os.Stat(p.ShimMeta())
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("meta perm %v", st.Mode().Perm())
		}
	}
	ents, _ := os.ReadDir(p.BinDir())
	for _, e := range ents {
		if e.Name() != home.ShimName() && e.Name() != ".shim.json" {
			t.Fatalf("leftover %q", e.Name())
		}
	}
	// Reinstall over an existing shim works.
	if _, err := Install(p); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
}

func TestIsFreshAndEnsure(t *testing.T) {
	exe := fakeExe(t)
	p := paths(t)
	if fresh, err := IsFresh(p); err != nil || fresh {
		t.Fatalf("missing shim fresh=%v err=%v", fresh, err)
	}
	if _, err := Ensure(p); err != nil {
		t.Fatal(err)
	}
	if fresh, err := IsFresh(p); err != nil || !fresh {
		t.Fatalf("after ensure fresh=%v err=%v", fresh, err)
	}
	st1, _ := os.Stat(p.ShimMeta())
	// Ensure on a fresh shim does not rewrite it.
	if _, err := Ensure(p); err != nil {
		t.Fatal(err)
	}
	st2, _ := os.Stat(p.ShimMeta())
	if !st1.ModTime().Equal(st2.ModTime()) {
		t.Fatal("fresh shim was rewritten")
	}

	upgrade(t, exe)
	if fresh, _ := IsFresh(p); fresh {
		t.Fatal("stale shim reported fresh")
	}
	if _, err := Ensure(p); err != nil {
		t.Fatal(err)
	}
	if fresh, _ := IsFresh(p); !fresh {
		t.Fatal("ensure did not refresh")
	}
	b, _ := os.ReadFile(p.ShimPath())
	if string(b) != "binary-v2-longer" {
		t.Fatalf("shim content %q", b)
	}

	// Missing shim with existing meta: not fresh.
	if err := os.Remove(p.ShimPath()); err != nil {
		t.Fatal(err)
	}
	if fresh, _ := IsFresh(p); fresh {
		t.Fatal("missing shim reported fresh")
	}
	// Corrupt meta: not fresh, no error.
	if _, err := Install(p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.ShimMeta(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if fresh, err := IsFresh(p); err != nil || fresh {
		t.Fatalf("corrupt meta fresh=%v err=%v", fresh, err)
	}
}

func TestIsFreshExecutableError(t *testing.T) {
	old := ExecutableFunc
	t.Cleanup(func() { ExecutableFunc = old })
	ExecutableFunc = func() (string, error) { return "", errors.New("no exe") }
	if _, err := Ensure(paths(t)); err == nil {
		t.Fatal("expected error")
	}
}

func TestCheckStale(t *testing.T) {
	exe := fakeExe(t)
	p := paths(t)
	// No meta: silently not stale.
	if CheckStale(p) {
		t.Fatal("no meta should not be stale")
	}
	if _, err := Install(p); err != nil {
		t.Fatal(err)
	}
	if CheckStale(p) {
		t.Fatal("fresh shim reported stale")
	}
	upgrade(t, exe)
	if !CheckStale(p) {
		t.Fatal("upgraded source not detected")
	}
	// CheckStale never rewrites anything.
	if !CheckStale(p) {
		t.Fatal("CheckStale must not refresh the shim")
	}
	// Source removed: stale.
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if !CheckStale(p) {
		t.Fatal("missing source should be stale")
	}
	// Unreadable meta: not stale.
	if err := os.WriteFile(p.ShimMeta(), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if CheckStale(p) {
		t.Fatal("bad meta should not be stale")
	}
}

func TestUninstall(t *testing.T) {
	fakeExe(t)
	p := paths(t)
	// Nothing installed: no error, nothing removed.
	if removed, err := Uninstall(p); err != nil || removed {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	if _, err := Install(p); err != nil {
		t.Fatal(err)
	}
	if removed, err := Uninstall(p); err != nil || !removed {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	for _, f := range []string{p.ShimPath(), p.ShimMeta()} {
		if _, err := os.Lstat(f); !os.IsNotExist(err) {
			t.Fatalf("%s still exists: %v", f, err)
		}
	}
}

func TestOnPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bin")
	sep := string(os.PathListSeparator)
	for _, c := range []struct {
		path string
		want bool
	}{
		{"", false},
		{"/usr/bin" + sep + "/bin", false},
		{"/usr/bin" + sep + dir, true},
		{dir + string(filepath.Separator) + sep + "/bin", true},
		{sep + dir + sep, true},
	} {
		if got := OnPath(c.path, dir); got != c.want {
			t.Errorf("OnPath(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}
