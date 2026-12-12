// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package home

import (
	"path/filepath"
	"runtime"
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
