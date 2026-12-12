// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package kubeconfig

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
)

func TestUpdateHoldsLockFromReadToWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := LockTimeout
	t.Cleanup(func() { LockTimeout = old })
	LockTimeout = 5 * time.Second

	// Two read-modify-write writers racing (dkctl apply and a kubectl
	// config change): neither change may be lost.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, tag := range []string{"A", "B"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- Update(path, func(existing []byte) ([]byte, error) {
				if _, err := os.Stat(path + ".lock"); err != nil {
					return nil, errors.New("lock not held while reading")
				}
				time.Sleep(100 * time.Millisecond) // widen the race window
				return append(existing, tag...), nil
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, _ := os.ReadFile(path)
	if s := string(got); len(s) != 3 || !strings.Contains(s, "A") || !strings.Contains(s, "B") {
		t.Fatalf("lost update: %q", s)
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Error("lock not released")
	}
	if fi, err := os.Stat(path); err != nil || (fi.Mode().Perm() != 0o600 && os.PathSeparator == '/') {
		t.Errorf("mode: %v %v", fi.Mode(), err)
	}
}

func TestUpdateMissingFileAndError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "kubeconfig")
	var seen []byte
	called := false
	if err := Update(path, func(existing []byte) ([]byte, error) {
		called, seen = true, existing
		return []byte("new"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if !called || seen != nil {
		t.Fatalf("missing file: called=%v existing=%q", called, seen)
	}
	boom := errors.New("boom")
	if err := Update(path, func([]byte) ([]byte, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new" {
		t.Errorf("file changed on fn error: %q", b)
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Error("lock not released after fn error")
	}
}

func TestRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("not removed")
	}
	if err := Remove(path); err != nil {
		t.Errorf("missing file: %v", err)
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Error("lock not released")
	}
}

func TestContextNamesPartial(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "config")
	broken := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(good, []byte("apiVersion: v1\nkind: Config\ncontexts:\n- name: kind-dev\n  context:\n    cluster: c\n    user: u\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, []byte("contexts: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	names, err := ContextNames([]string{good, broken})
	if err == nil {
		t.Fatal("broken file must be reported")
	}
	if !names["kind-dev"] {
		t.Errorf("names from the readable file lost: %v", names)
	}
}

func TestCurrentContextKeptWhenUserContextsUnknown(t *testing.T) {
	f := newFixture(t)
	first := load(t, f.gen(t, nil, nil).Data)
	first.CurrentContext = "kind-dev"
	b, _ := clientcmd.Write(*first)
	r, err := Generate(Input{Catalog: f.cat, Profiles: profiles(f.cat), Executable: f.exe, Home: f.home, Existing: b, UserContextsUnknown: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg := load(t, r.Data); cfg.CurrentContext != "kind-dev" || len(r.Notices) != 0 {
		t.Fatalf("current %q notices %v", cfg.CurrentContext, r.Notices)
	}
	// An empty current-context is still set.
	r, err = Generate(Input{Catalog: f.cat, Profiles: profiles(f.cat), Executable: f.exe, Home: f.home, UserContextsUnknown: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg := load(t, r.Data); cfg.CurrentContext != "alpha-ro" {
		t.Fatalf("empty current: %q", cfg.CurrentContext)
	}
}

// A current-context naming a dkctl context that this run removes is reset
// even when some user kubeconfig files could not be read.
func TestRemovedDkctlCurrentContextResetWhenUserContextsUnknown(t *testing.T) {
	f := newFixture(t)
	first := load(t, f.gen(t, nil, nil).Data)
	first.CurrentContext = "beta-ro"
	b, _ := clientcmd.Write(*first)
	cat := *f.cat
	cat.Clusters = cat.Clusters[:1] // drop beta
	r, err := Generate(Input{Catalog: &cat, Profiles: profiles(&cat), Executable: f.exe, Home: f.home, Existing: b, UserContextsUnknown: true})
	if err != nil {
		t.Fatal(err)
	}
	if cfg := load(t, r.Data); cfg.CurrentContext != "alpha-ro" || len(r.Notices) != 1 {
		t.Fatalf("current %q notices %v", cfg.CurrentContext, r.Notices)
	}
}
