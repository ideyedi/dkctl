// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration && dkctltest

package integration

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/standard"
	"github.com/ideyedi/dkctl/test/testenv"
)

// stdRepo is a throwaway standard repository: a work tree built from
// test/testdata/standard-repo plus a bare clone served as file://.
type stdRepo struct {
	t    *testing.T
	work string
	bare string
	// URL is the file:// URL of the bare repository.
	URL string
	// SignKey is the private key used to sign new commits ("" = unsigned).
	SignKey string
}

// gitEnv isolates test git commands from any system or user git config.
func gitTestEnv() []string {
	return append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=dkctl-test", "GIT_AUTHOR_EMAIL=dkctl-test@example.invalid",
		"GIT_COMMITTER_NAME=dkctl-test", "GIT_COMMITTER_EMAIL=dkctl-test@example.invalid",
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
	)
}

func runGitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitTestEnv()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, errb.String())
	}
	return strings.TrimSpace(out.String())
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// fileURL returns a file:// URL for an absolute path.
func fileURL(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}

// newStdRepo creates the repositories with the fixture as first commit on
// branch "stable" (the build default ref).
func newStdRepo(t *testing.T, signKey string) *stdRepo {
	t.Helper()
	requireGit(t)
	root := t.TempDir()
	r := &stdRepo{t: t, work: filepath.Join(root, "work"), bare: filepath.Join(root, "standard.git"), SignKey: signKey}
	r.URL = fileURL(r.bare)
	runGitT(t, root, "init", "--quiet", "--bare", "-b", "stable", r.bare)
	runGitT(t, root, "init", "--quiet", "-b", "stable", r.work)
	runGitT(t, r.work, "remote", "add", "origin", r.bare)
	copyDir(t, testenv.ModuleRoot(t)+"/test/testdata/standard-repo", r.work)
	r.commitAll("initial")
	return r
}

// commit applies mutate to the work tree, commits, pushes and returns the
// new commit SHA.
func (r *stdRepo) commit(msg string, mutate func(dir string)) string {
	r.t.Helper()
	if mutate != nil {
		mutate(r.work)
	}
	return r.commitAll(msg)
}

func (r *stdRepo) commitAll(msg string) string {
	r.t.Helper()
	runGitT(r.t, r.work, "add", "-A")
	args := []string{"-c", "commit.gpgsign=false"}
	if r.SignKey != "" {
		args = []string{"-c", "gpg.format=ssh", "-c", "user.signingkey=" + r.SignKey, "-c", "commit.gpgsign=true"}
	}
	args = append(args, "commit", "--quiet", "--allow-empty", "-m", msg)
	runGitT(r.t, r.work, args...)
	runGitT(r.t, r.work, "push", "--quiet", "origin", "stable")
	return runGitT(r.t, r.work, "rev-parse", "HEAD")
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func editFile(t *testing.T, path, old, repl string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s lacks %q", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, repl, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// stdEnv prepares an isolated environment with the 9.4 untouched check, a
// fixed exec path for generated kubeconfigs and signature verification
// switched off (the fixture commits are unsigned): DKCTL_TEST_ALLOWED_SIGNERS
// points at an empty file, so the tests do not depend on the embedded
// trust/allowed_signers. Tests that verify signatures set it again.
func stdEnv(t *testing.T) (*testenv.Env, home.Paths) {
	t.Helper()
	requireGit(t)
	e := testenv.New(t)
	e.AssertUntouched()
	t.Setenv("DKCTL_EXTRA_ENDPOINT_HOSTS", "")
	noSigners := filepath.Join(t.TempDir(), "allowed_signers-empty")
	if err := os.WriteFile(noSigners, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(standard.EnvTestAllowedSigners, noSigners)
	prev := kubeconfig.ExecutableFunc
	exe := filepath.Join(e.Root, "bin", "dkctl")
	kubeconfig.ExecutableFunc = func() (string, error) { return exe, nil }
	t.Cleanup(func() { kubeconfig.ExecutableFunc = prev })
	return e, home.Paths{Root: e.DkctlHome}
}

// syncOut runs Sync and returns stdout, stderr and the error.
func syncOut(t *testing.T, p home.Paths, opts standard.SyncOptions) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	opts.Stdout, opts.Stderr = &out, &errb
	_, err := standard.Sync(t.Context(), p, opts)
	return out.String(), errb.String(), err
}

func mustSync(t *testing.T, p home.Paths, opts standard.SyncOptions) (string, string) {
	t.Helper()
	out, errs, err := syncOut(t, p, opts)
	if err != nil {
		t.Fatalf("sync: %v\nstderr: %s", err, errs)
	}
	return out, errs
}

// snapshotFile returns the content of path ("" when absent).
func snapshotFile(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

// treeSums returns path → content for every file under dir.
func treeSums(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		out[filepath.ToSlash(rel)] = snapshotFile(path)
		return nil
	})
	return out
}

func sameTree(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func noLeftovers(t *testing.T, p home.Paths) {
	t.Helper()
	entries, _ := os.ReadDir(p.StandardDir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".old-") || strings.HasPrefix(e.Name(), ".staging-") || strings.HasPrefix(e.Name(), ".verify-") {
			t.Errorf("leftover %s", e.Name())
		}
	}
}
