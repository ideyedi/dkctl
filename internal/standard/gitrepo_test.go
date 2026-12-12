// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitT runs git in dir with an environment isolated from the user's and
// system git config and returns trimmed stdout.
func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return gitTIn(t, dir, nil, args...)
}

// gitTIn is gitT with stdin.
func gitTIn(t *testing.T, dir string, stdin []byte, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(gitBaseEnv(os.Environ()),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=dkctl-test", "GIT_AUTHOR_EMAIL=dkctl-test@example.invalid",
		"GIT_COMMITTER_NAME=dkctl-test", "GIT_COMMITTER_EMAIL=dkctl-test@example.invalid",
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
	)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, errb.String())
	}
	return strings.TrimSpace(out.String())
}

// requireGitT skips when git is missing and returns its path.
func requireGitT(t *testing.T) string {
	t.Helper()
	g, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	return g
}

// newFixtureRepo creates a git repository (branch "stable") whose first,
// unsigned commit is the standard fixture and returns its directory.
func newFixtureRepo(t *testing.T) string {
	t.Helper()
	requireGitT(t)
	dir := filepath.Join(t.TempDir(), "repo")
	gitT(t, t.TempDir(), "init", "--quiet", "-b", "stable", dir)
	copyTree(t, fixtureDir(t), dir)
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "fixture")
	return dir
}

// isolateGitConfig points the git config used by runGit at a fresh global
// file (content cfg) and disables the system file.
func isolateGitConfig(t *testing.T, cfg string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gitconfig")
	writeFile(t, path, cfg)
	t.Setenv("GIT_CONFIG_GLOBAL", path)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// disableVerification makes allowedSigners report verification off for
// the duration of the test.
func disableVerification(t *testing.T) {
	t.Helper()
	setAllowedSigners(t, nil)
}

// setAllowedSigners replaces the effective allowed_signers content.
func setAllowedSigners(t *testing.T, data []byte) {
	t.Helper()
	prev := allowedSignersOverride
	allowedSignersOverride = func() ([]byte, bool) { return data, true }
	t.Cleanup(func() { allowedSignersOverride = prev })
}

// fileURLForTest returns a file:// URL for an absolute path.
func fileURLForTest(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}
