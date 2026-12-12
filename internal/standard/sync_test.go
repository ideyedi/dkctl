// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"errors"
	"os"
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
