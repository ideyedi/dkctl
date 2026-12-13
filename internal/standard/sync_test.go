// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/internal/home"
)

// syncSetup prepares an isolated home and a fixture repository with
// signature verification off.
func syncSetup(t *testing.T) (home.Paths, string) {
	t.Helper()
	p, url := syncSetupWithOverride(t)
	disableVerification(t)
	return p, url
}

// syncSetupWithOverride is syncSetup leaving allowedSigners as built.
func syncSetupWithOverride(t *testing.T) (home.Paths, string) {
	t.Helper()
	p := newHome(t)
	isolateGitConfig(t, "")
	fakeExecutable(t)
	t.Setenv("DKCTL_EXTRA_ENDPOINT_HOSTS", "")
	return p, fileURLForTest(newFixtureRepo(t))
}

func TestSyncMissingSHAIsRefMissing(t *testing.T) {
	p, url := syncSetup(t)
	for _, sha := range []string{strings.Repeat("1", 40), strings.Repeat("a", 64)} {
		_, err := Sync(t.Context(), p, SyncOptions{Repo: url, Ref: sha})
		if ExitCodeOf(err) != ExitRefMissing || !strings.HasPrefix(err.Error(), "ref '"+sha+"'를 찾을 수 없습니다.") {
			t.Errorf("%s: got %d %v", sha[:8], ExitCodeOf(err), err)
		}
	}
}

func failingApply(t *testing.T) {
	t.Helper()
	prev := applyFunc
	applyFunc = func(hp home.Paths, o ApplyOptions) (*ApplyResult, error) {
		// Write the kubeconfig and k9s files, then fail.
		if _, err := Apply(hp, o); err != nil {
			return nil, err
		}
		return nil, errors.New("injected apply failure")
	}
	t.Cleanup(func() { applyFunc = prev })
}

// TestFirstSyncApplyFailureRestores checks that a failed first sync (no
// previous standard to re-apply) leaves the kubeconfig and k9s directory
// as they were (6.2.2 step 10).
func TestFirstSyncApplyFailureRestores(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		p, url := syncSetup(t)
		failingApply(t)
		_, err := Sync(t.Context(), p, SyncOptions{Repo: url, Ref: "stable"})
		if err == nil || !strings.Contains(err.Error(), "injected apply failure") {
			t.Fatalf("got %v", err)
		}
		if _, err := os.Stat(p.Kubeconfig()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("kubeconfig written by the failed first sync remains: %v", err)
		}
		if _, err := os.Stat(p.K9sDir()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("k9s directory created by the failed first sync remains: %v", err)
		}
		if _, err := os.Stat(p.StandardCurrent()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("current/ remains: %v", err)
		}
		if _, err := os.Stat(p.StateFile()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("state.json written: %v", err)
		}
	})
	t.Run("existing", func(t *testing.T) {
		p, url := syncSetup(t)
		kube := "apiVersion: v1\nkind: Config\nclusters: []\ncontexts:\n- name: mine\n  context:\n    cluster: c\n    user: u\ncurrent-context: mine\nusers: []\n"
		writeFile(t, p.Kubeconfig(), kube)
		keep := filepath.Join(p.K9sDir(), "keep.txt")
		writeFile(t, keep, "x")
		failingApply(t)
		if _, err := Sync(t.Context(), p, SyncOptions{Repo: url, Ref: "stable"}); err == nil {
			t.Fatal("sync must fail")
		}
		if got, _ := os.ReadFile(p.Kubeconfig()); string(got) != kube {
			t.Errorf("kubeconfig not restored:\n%s", got)
		}
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("pre-existing k9s directory touched: %v", err)
		}
	})
}

// TestFindSSHKeygen checks which ssh-keygen verifies signatures, with fake
// Git for Windows layouts: on Windows the copy next to the git that dkctl
// runs (<Git>/usr/bin, what git itself ran before gpg.ssh.program was
// pinned) wins over PATH, which may hold the older Windows OpenSSH client;
// elsewhere PATH wins and the copy next to git is the fallback.
func TestFindSSHKeygen(t *testing.T) {
	root := t.TempDir()
	gitRoot := filepath.Join(root, "Git")
	pathKeygen := filepath.Join(root, "System32", "OpenSSH", "ssh-keygen.exe")
	for _, f := range []string{
		filepath.Join(gitRoot, "usr", "bin", "ssh-keygen.exe"),
		filepath.Join(gitRoot, "usr", "bin", "ssh-keygen"),
		pathKeygen,
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	onPath := func(string) (string, error) { return pathKeygen, nil }
	notOnPath := func(string) (string, error) { return "", exec.ErrNotFound }
	bundledExe := filepath.Join(gitRoot, "usr", "bin", "ssh-keygen.exe")
	bundled := filepath.Join(gitRoot, "usr", "bin", "ssh-keygen")
	for _, c := range []struct {
		name, goos, gitBin string
		look               func(string) (string, error)
		want               string
	}{
		{"windows cmd/git.exe beats PATH", "windows", filepath.Join(gitRoot, "cmd", "git.exe"), onPath, bundledExe},
		{"windows bin/git.exe beats PATH", "windows", filepath.Join(gitRoot, "bin", "git.exe"), onPath, bundledExe},
		{"windows mingw64/bin/git.exe beats PATH", "windows", filepath.Join(gitRoot, "mingw64", "bin", "git.exe"), onPath, bundledExe},
		{"windows git without a bundled copy uses PATH", "windows", filepath.Join(root, "other", "cmd", "git.exe"), onPath, pathKeygen},
		{"windows without git uses PATH", "windows", "", onPath, pathKeygen},
		{"linux PATH first", "linux", filepath.Join(gitRoot, "cmd", "git"), onPath, pathKeygen},
		{"linux falls back to the copy next to git", "linux", filepath.Join(gitRoot, "cmd", "git"), notOnPath, bundled},
		{"windows bundled without PATH", "windows", filepath.Join(gitRoot, "cmd", "git.exe"), notOnPath, bundledExe},
	} {
		got, err := findSSHKeygen(c.goos, c.gitBin, c.look, isRegularFile)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	// Nothing found: PATH's error. A directory named like the program
	// does not count.
	dirGit := filepath.Join(root, "DirGit")
	if err := os.MkdirAll(filepath.Join(dirGit, "usr", "bin", "ssh-keygen.exe"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := findSSHKeygen("windows", filepath.Join(dirGit, "cmd", "git.exe"), notOnPath, isRegularFile); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}
