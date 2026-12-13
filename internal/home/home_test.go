// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package home

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"k8s.io/client-go/util/homedir"
)

func TestResolvePrecedence(t *testing.T) {
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", uh)
	}
	t.Setenv(EnvHome, "")
	p, err := Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(UserHome(), DirName); p.Root != want {
		t.Fatalf("default home = %q, want %q", p.Root, want)
	}

	env := t.TempDir()
	t.Setenv(EnvHome, env)
	p, _ = Resolve("")
	if p.Root != env {
		t.Fatalf("env home = %q, want %q", p.Root, env)
	}

	flag := t.TempDir()
	p, _ = Resolve(flag)
	if p.Root != flag {
		t.Fatalf("flag home = %q, want %q", p.Root, flag)
	}
}

func TestResolveRelativeIsAbsolute(t *testing.T) {
	p, err := Resolve("rel/dir")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(p.Root) {
		t.Fatalf("not absolute: %q", p.Root)
	}
}

// A leading "~" is the user home for --home, --home= and DKCTL_HOME (the
// shell does not expand it after "=" or inside quotes).
func TestResolveExpandsTilde(t *testing.T) {
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("USERPROFILE", uh)
	t.Setenv(EnvHome, "")
	cases := map[string]string{
		"~":        uh,
		"~/dk":     filepath.Join(uh, "dk"),
		"~/a/b/":   filepath.Join(uh, "a", "b"),
		"~user/dk": "",
	}
	if runtime.GOOS == "windows" {
		cases[`~\dk`] = filepath.Join(uh, "dk")
	}
	for in, want := range cases {
		p, err := Resolve(in)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", in, err)
		}
		if want == "" {
			// Not a "~/" form: kept literally (relative to the cwd).
			if filepath.Base(p.Root) != "dk" || !strings.Contains(p.Root, "~user") {
				t.Errorf("Resolve(%q) = %q, want literal relative path", in, p.Root)
			}
			continue
		}
		if p.Root != want {
			t.Errorf("Resolve(%q) = %q, want %q", in, p.Root, want)
		}
	}
	t.Setenv(EnvHome, "~/from-env")
	if p, err := Resolve(""); err != nil || p.Root != filepath.Join(uh, "from-env") {
		t.Fatalf("DKCTL_HOME=~/from-env: %q %v", p.Root, err)
	}
}

func TestExpandTildeUnixKeepsBackslash(t *testing.T) {
	t.Setenv("HOME", "/u")
	t.Setenv("USERPROFILE", "/u")
	if got, err := expandTilde(`~\dk`, "linux"); err != nil || got != `~\dk` {
		t.Fatalf("linux: %q %v", got, err)
	}
	if got, err := expandTilde(`~\dk`, "windows"); err != nil || got != UserHome()+`\dk` {
		t.Fatalf("windows: %q %v", got, err)
	}
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("HOMEDRIVE", "")
	t.Setenv("HOMEPATH", "")
	if UserHome() == "" {
		if _, err := expandTilde("~/dk", runtime.GOOS); err == nil {
			t.Fatal("expected an error without a user home")
		}
	}
}

// A home that exists but is not a directory, or a dangling symlink, is
// reported once with a hint instead of raw mkdir/stat errors later.
func TestResolveRejectsNonDirectory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(file)
	// The path follows the sentence (no particle after a variable path).
	if !errors.Is(err, ErrNotDir) || !strings.Contains(err.Error(), "dkctl 홈이 디렉터리가 아닙니다: "+fmt.Sprintf("%q", file)) || !strings.Contains(err.Error(), "DKCTL_HOME") {
		t.Fatalf("file home: %v", err)
	}
	t.Setenv(EnvHome, file)
	if _, err := Resolve(""); !errors.Is(err, ErrNotDir) {
		t.Fatalf("DKCTL_HOME file: %v", err)
	}

	// Missing paths and directories are fine.
	if _, err := Resolve(filepath.Join(dir, "missing")); err != nil {
		t.Fatalf("missing: %v", err)
	}
	if _, err := Resolve(dir); err != nil {
		t.Fatalf("dir: %v", err)
	}

	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "nowhere"), link); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	_, err = Resolve(link)
	if !errors.Is(err, ErrNotDir) || !strings.Contains(err.Error(), "dkctl 홈이 없는 경로를 가리키는 심볼릭 링크입니다: "+fmt.Sprintf("%q", link)) {
		t.Fatalf("dangling symlink: %v", err)
	}
	// A symlink to a directory is a valid home.
	good := filepath.Join(dir, "good")
	if err := os.Symlink(dir, good); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(good); err != nil {
		t.Fatalf("symlink to dir: %v", err)
	}
}

// UserHome must agree with client-go so that ~/.kube/config is the same file
// kubectl reads, including on Windows when HOME and USERPROFILE differ.
func TestUserHomeMatchesClientGo(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	t.Setenv("HOME", a)
	t.Setenv("USERPROFILE", b)
	if got, want := UserHome(), homedir.HomeDir(); got != want {
		t.Fatalf("UserHome()=%q, homedir.HomeDir()=%q", got, want)
	}
}

func TestPaths(t *testing.T) {
	p := Paths{Root: filepath.FromSlash("/h")}
	cases := map[string]string{
		p.Kubeconfig():      "/h/kubeconfig",
		p.K9sDir():          "/h/k9s",
		p.StateFile():       "/h/standard/state.json",
		p.StandardLock():    "/h/standard/.lock",
		p.EKSCacheDir():     "/h/cache/eks",
		p.AWSCacheDir():     "/h/cache/aws",
		p.KubeCacheDir():    "/h/cache/kube",
		p.KubeCacheStamp():  "/h/cache/.kube-tightened", // outside the tree it describes
		p.LogsK9sDir():      "/h/logs/k9s",
		p.OverridesK9sDir(): "/h/overrides/k9s",
		p.ShimMeta():        "/h/bin/.shim.json",
	}
	for got, want := range cases {
		if got != filepath.FromSlash(want) {
			t.Errorf("got %q want %q", got, want)
		}
	}
	if runtime.GOOS == "windows" && filepath.Base(p.ShimPath()) != "kubectl.exe" {
		t.Errorf("shim name %q", p.ShimPath())
	}
}
