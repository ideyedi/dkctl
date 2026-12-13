// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/test/testenv"
)

// TestMain removes the dkctl binaries built by testenv.BuildDkctl (about
// 200MB each) from the temp directory after the run.
func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}

// dkctlBin returns the dkctl binary for integration tests. It is always
// built with the dkctltest tag so DKCTL_TEST_ALLOWED_SIGNERS can replace
// the embedded trust/allowed_signers (6.2.2 step 5): tests that sync
// unsigned fixture commits keep working once the owner commits a key.
// Using one tag set for every test also means a single build per run.
func dkctlBin(t *testing.T) string {
	t.Helper()
	return testenv.BuildDkctl(t, "dkctltest")
}

// TestKubectlKubercSetWritesOnlyKuberc pins what user-guide 6 and
// architecture 3 say about kuberc: dkctl itself never writes it, but the
// user's own `dkctl kubectl kuberc set` writes the kuberc file (upstream
// kubectl behaviour, spec 1.2; like `kubectl config`, a write of the
// user's own kubectl command, not a second D10 exception), and nothing
// else under ~/.kube, ~/.aws or the k9s dirs changes.
func TestKubectlKubercSetWritesOnlyKuberc(t *testing.T) {
	e := testenv.New(t)
	e.AssertUntouched(e.Kuberc)
	bin := dkctlBin(t)

	r := e.Run(bin, "kubectl", "kuberc", "set", "--section", "aliases", "--name", "gp", "--command", "get", "--prependarg", "pods")
	if r.Code != 0 {
		t.Fatalf("kuberc set:\n%s", r.Combined())
	}
	if got := testenv.ReadFile(t, e.Kuberc); !strings.Contains(got, "name: gp") {
		t.Fatalf("kuberc set did not write %s:\n%s", e.Kuberc, got)
	}
}

// renameDeleteKubeconfig is a user kubeconfig whose current context u1 is
// defined in the user file (no dkctl contexts involved).
const renameDeleteKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: c1
  cluster:
    server: https://127.0.0.1:1
users:
- name: u
  user:
    token: test-token
contexts:
- name: u1
  context:
    cluster: c1
    user: u
- name: u2
  context:
    cluster: c1
    user: u
current-context: u1
`

// TestKubectlRenameDeleteCurrentUserContext pins what user-guide 6 and
// architecture 3 say about `kubectl config rename-context` and
// `delete-context` of a context defined in the user file that is the user
// file's current-context (upstream clientcmd behaviour in the dkctl chain).
//
// The rename/delete subtests cover the special case where it is also the
// chain's current-context (the dkctl kubeconfig has none of its own):
//   - rename: the entry is renamed in the user file, the new name is written
//     as current-context to the dkctl kubeconfig, and the user file keeps the
//     old name (so kubectl outside the chain fails).
//   - delete: the entry is removed from the user file and no new
//     current-context is written anywhere, so the chain fails too until
//     another context is chosen; use-context on the user file fixes both
//     while the dkctl kubeconfig has no current-context of its own.
//
// The "own current" subtests cover the usual state after `config sync` or
// `dkctl use`: the dkctl kubeconfig has its own current-context. Then
// nothing is written to the dkctl kubeconfig, delete prints no
// active-context warning, the chain keeps working, and only kubectl outside
// the chain (the user file alone) fails.
func TestKubectlRenameDeleteCurrentUserContext(t *testing.T) {
	bin := dkctlBin(t)
	// currentOf returns the current-context recorded in one file only.
	currentOf := func(t *testing.T, e *testenv.Env, file string) string {
		t.Helper()
		r := e.Run(bin, "kubectl", "--kubeconfig", file, "config", "view", "-o", "jsonpath={.current-context}")
		if r.Code != 0 {
			t.Fatalf("config view %s:\n%s", file, r.Combined())
		}
		return strings.TrimSpace(r.Stdout)
	}
	chainCurrent := func(t *testing.T, e *testenv.Env) string {
		t.Helper()
		r := e.Run(bin, "kubectl", "config", "view", "--minify", "-o", "jsonpath={.current-context}")
		if r.Code != 0 {
			return "error: " + strings.TrimSpace(r.Stderr)
		}
		return strings.TrimSpace(r.Stdout)
	}
	setup := func(t *testing.T) (*testenv.Env, string) {
		t.Helper()
		e := testenv.New(t)
		testenv.WriteFile(t, e.UserKubeconfig, renameDeleteKubeconfig)
		// The user runs kubectl config themselves: the D10 exception.
		e.AssertUntouched(e.UserKubeconfig)
		return e, filepath.Join(e.DkctlHome, "kubeconfig")
	}

	t.Run("rename", func(t *testing.T) {
		e, dk := setup(t)
		if r := e.Run(bin, "kubectl", "config", "rename-context", "u1", "u1new"); r.Code != 0 {
			t.Fatalf("rename-context:\n%s", r.Combined())
		}
		if got := currentOf(t, e, dk); got != "u1new" {
			t.Errorf("dkctl kubeconfig current-context = %q, want u1new", got)
		}
		if got := currentOf(t, e, e.UserKubeconfig); got != "u1" {
			t.Errorf("user file current-context = %q, want the old name u1", got)
		}
		if got := chainCurrent(t, e); got != "u1new" {
			t.Errorf("chain current-context = %q, want u1new", got)
		}
		if got := testenv.ReadFile(t, e.UserKubeconfig); !strings.Contains(got, "name: u1new") {
			t.Errorf("user file was not renamed:\n%s", got)
		}
	})

	t.Run("delete", func(t *testing.T) {
		e, dk := setup(t)
		r := e.Run(bin, "kubectl", "config", "delete-context", "u1")
		if r.Code != 0 {
			t.Fatalf("delete-context:\n%s", r.Combined())
		}
		if !strings.Contains(r.Stderr, "removed your active context") {
			t.Errorf("no upstream active-context warning:\n%s", r.Combined())
		}
		if got := testenv.ReadFile(t, e.UserKubeconfig); strings.Contains(got, "name: u1\n") {
			t.Errorf("u1 still in the user file:\n%s", got)
		}
		if got := currentOf(t, e, dk); got != "" {
			t.Errorf("dkctl kubeconfig current-context = %q, want none written", got)
		}
		if got := currentOf(t, e, e.UserKubeconfig); got != "u1" {
			t.Errorf("user file current-context = %q, want the deleted u1", got)
		}
		g := e.Run(bin, "kubectl", "get", "ns")
		if g.Code == 0 || !strings.Contains(g.Stderr, `context was not found for specified context: u1`) {
			t.Errorf("chain should fail with context not found:\n%s", g.Combined())
		}
		// Choosing another context in the user file fixes the chain too.
		if r := e.Run(bin, "kubectl", "--kubeconfig", e.UserKubeconfig, "config", "use-context", "u2"); r.Code != 0 {
			t.Fatalf("use-context u2:\n%s", r.Combined())
		}
		if got := chainCurrent(t, e); got != "u2" {
			t.Errorf("chain current-context after the fix = %q, want u2", got)
		}
	})

	// ownCurrent gives the dkctl kubeconfig a current-context of its own,
	// as `config sync` or `dkctl use` does: a new context goes to the first
	// file of the chain, and use-context writes current-context there too.
	ownCurrent := func(t *testing.T, e *testenv.Env, dk string) {
		t.Helper()
		for _, args := range [][]string{
			{"kubectl", "config", "set-context", "own", "--cluster=c1", "--user=u"},
			{"kubectl", "config", "use-context", "own"},
		} {
			if r := e.Run(bin, args...); r.Code != 0 {
				t.Fatalf("%v:\n%s", args, r.Combined())
			}
		}
		if got := currentOf(t, e, dk); got != "own" {
			t.Fatalf("dkctl kubeconfig current-context = %q, want own", got)
		}
	}
	// outsideFails checks that kubectl on the user file alone (kubectl
	// outside the chain) fails because the user file still names u1.
	outsideFails := func(t *testing.T, e *testenv.Env) {
		t.Helper()
		g := e.Run(bin, "kubectl", "--kubeconfig", e.UserKubeconfig, "get", "ns")
		if g.Code == 0 || !strings.Contains(g.Stderr, `context was not found for specified context: u1`) {
			t.Errorf("kubectl outside the chain should fail with context not found:\n%s", g.Combined())
		}
		if r := e.Run(bin, "kubectl", "--kubeconfig", e.UserKubeconfig, "config", "use-context", "u2"); r.Code != 0 {
			t.Fatalf("use-context u2 on the user file:\n%s", r.Combined())
		}
		if got := currentOf(t, e, e.UserKubeconfig); got != "u2" {
			t.Errorf("user file current-context after the fix = %q, want u2", got)
		}
	}

	t.Run("rename with own current", func(t *testing.T) {
		e, dk := setup(t)
		ownCurrent(t, e, dk)
		if r := e.Run(bin, "kubectl", "config", "rename-context", "u1", "u1new"); r.Code != 0 {
			t.Fatalf("rename-context:\n%s", r.Combined())
		}
		if got := testenv.ReadFile(t, e.UserKubeconfig); !strings.Contains(got, "name: u1new") {
			t.Errorf("user file was not renamed:\n%s", got)
		}
		if got := currentOf(t, e, dk); got != "own" {
			t.Errorf("dkctl kubeconfig current-context = %q, want own (nothing written)", got)
		}
		if got := chainCurrent(t, e); got != "own" {
			t.Errorf("chain current-context = %q, want own", got)
		}
		if got := currentOf(t, e, e.UserKubeconfig); got != "u1" {
			t.Errorf("user file current-context = %q, want the old name u1", got)
		}
		outsideFails(t, e)
	})

	t.Run("delete with own current", func(t *testing.T) {
		e, dk := setup(t)
		ownCurrent(t, e, dk)
		r := e.Run(bin, "kubectl", "config", "delete-context", "u1")
		if r.Code != 0 {
			t.Fatalf("delete-context:\n%s", r.Combined())
		}
		if strings.Contains(r.Combined(), "removed your active context") {
			t.Errorf("unexpected active-context warning:\n%s", r.Combined())
		}
		if got := testenv.ReadFile(t, e.UserKubeconfig); strings.Contains(got, "name: u1\n") {
			t.Errorf("u1 still in the user file:\n%s", got)
		}
		if got := currentOf(t, e, dk); got != "own" {
			t.Errorf("dkctl kubeconfig current-context = %q, want own (nothing written)", got)
		}
		if got := chainCurrent(t, e); got != "own" {
			t.Errorf("chain current-context = %q, want own (the chain keeps working)", got)
		}
		if got := currentOf(t, e, e.UserKubeconfig); got != "u1" {
			t.Errorf("user file current-context = %q, want the deleted u1", got)
		}
		outsideFails(t, e)
	})
}
