// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package testenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// leakyVars are developer or git-hook variables that must not reach tests
// (spec 9.2).
var leakyVars = map[string]string{
	"AWS_ENDPOINT_URL":                    "http://localhost:4566",
	"AWS_USE_FIPS_ENDPOINT":               "true",
	"AWS_USE_DUALSTACK_ENDPOINT":          "true",
	"AWS_STS_REGIONAL_ENDPOINTS":          "legacy",
	"AWS_IGNORE_CONFIGURED_ENDPOINT_URLS": "true",
	"DKCTL_TEST_ALLOWED_SIGNERS":          "/nonexistent/allowed_signers",
	"DKCTL_LOG_LEVEL":                     "debug",
	"DKCTL_EXEC_LOG":                      "/nonexistent/exec-credential.log",
	"GIT_DIR":                             "/nonexistent/.git",
	"GIT_WORK_TREE":                       "/nonexistent",
	"GIT_INDEX_FILE":                      "/nonexistent/.git/index",
	"GIT_CONFIG_GLOBAL":                   "/nonexistent/gitconfig",
	"GIT_CONFIG_COUNT":                    "1",
	"GIT_CONFIG_KEY_0":                    "core.bare",
	"GIT_CONFIG_VALUE_0":                  "true",
}

func TestNewRemovesLeakyVariables(t *testing.T) {
	for k, v := range leakyVars {
		t.Setenv(k, v)
	}
	e := New(t)
	for k := range leakyVars {
		switch k {
		case "GIT_CONFIG_GLOBAL":
			if got := os.Getenv(k); got != e.GitConfig {
				t.Errorf("%s = %q, want the empty test config", k, got)
			}
		default:
			if v, ok := os.LookupEnv(k); ok {
				t.Errorf("%s is still set (%q)", k, v)
			}
		}
	}
	for _, kv := range e.GitEnv() {
		if strings.HasPrefix(kv, "GIT_DIR=") || strings.HasPrefix(kv, "GIT_INDEX_FILE=") || strings.HasPrefix(kv, "GIT_CONFIG_KEY_0=") {
			t.Errorf("GitEnv keeps %s", kv)
		}
	}
	if b, err := os.ReadFile(e.GitConfig); err != nil || len(b) != 0 {
		t.Fatalf("GitConfig must be an empty file: %v %q", err, b)
	}
}

func TestWithoutGitVars(t *testing.T) {
	in := []string{"PATH=/bin", "GIT_DIR=/x/.git", "GIT_EXEC_PATH=/usr/libexec/git-core", "GIT_CONFIG_PARAMETERS='a.b'='c'", "HOME=/h"}
	got := strings.Join(withoutGitVars(in), " ")
	if got != "PATH=/bin GIT_EXEC_PATH=/usr/libexec/git-core HOME=/h" {
		t.Fatalf("withoutGitVars = %q", got)
	}
}

// TestGitEnvIgnoresHookRepository runs the fixture git sequence of the
// integration tests with GIT_DIR/GIT_INDEX_FILE pointing at another
// repository, as a pre-commit hook in a linked worktree exports them: the
// other repository must not change.
func TestGitEnvIgnoresHookRepository(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not found")
	}
	outer := t.TempDir()
	run := func(dir string, env []string, args ...string) string {
		t.Helper()
		c := exec.Command(git, args...)
		c.Dir = dir
		c.Env = env
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	base := append(withoutGitVars(os.Environ()), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	run(outer, base, "init", "-q", "-b", "main")
	WriteFile(t, filepath.Join(outer, "keep.txt"), "keep\n")
	run(outer, base, "add", "-A")
	run(outer, base, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "outer")
	head := run(outer, base, "rev-parse", "HEAD")

	t.Setenv("GIT_DIR", filepath.Join(outer, ".git"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(outer, ".git", "index"))
	e := New(t)
	fixture := filepath.Join(e.Root, "fixture")
	WriteFile(t, filepath.Join(fixture, "clusters.yaml"), "x: 1\n")
	run(fixture, e.GitEnv(), "init", "-q", "-b", "stable")
	run(fixture, e.GitEnv(), "add", "-A")
	run(fixture, e.GitEnv(), "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")

	if got := run(outer, base, "rev-parse", "HEAD"); got != head {
		t.Fatalf("outer repository HEAD moved from %s to %s", head, got)
	}
	if got := run(fixture, e.GitEnv(), "log", "--format=%s"); got != "fixture" {
		t.Fatalf("fixture log = %q", got)
	}
}
