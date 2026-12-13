// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration && dkctltest

package integration

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/standard"
)

// testSigningKey generates a throwaway ed25519 key pair and returns the
// private key path and the allowed_signers line for it.
func testSigningKey(t *testing.T, dir, name string) (key, allowed string) {
	t.Helper()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed")
	}
	key = filepath.Join(dir, name)
	cmd := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "dkctl-test", "-f", key)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(pub))
	return key, "dkctl-test namespaces=\"git\" " + f[0] + " " + f[1] + "\n"
}

func TestSyncSignatureVerification(t *testing.T) {
	_, p := stdEnv(t)
	keys := t.TempDir()
	keyA, allowedA := testSigningKey(t, keys, "a")
	keyB, _ := testSigningKey(t, keys, "b")
	signers := filepath.Join(keys, "allowed_signers")
	if err := os.WriteFile(signers, []byte(allowedA), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(standard.EnvTestAllowedSigners, signers)

	r := newStdRepo(t, keyA)
	_, errs := mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})
	if strings.Contains(errs, "서명을 확인하지 않습니다") {
		t.Errorf("verification must be enabled: %s", errs)
	}
	good := runGitT(t, r.work, "rev-parse", "HEAD")
	cur := treeSums(t, p.StandardCurrent())

	for name, sign := range map[string]string{"unsigned": "", "unknown key": keyB} {
		t.Run(name, func(t *testing.T) {
			r.SignKey = sign
			bad := r.commit(name, func(dir string) {
				editFile(t, filepath.Join(dir, "k9s", "aliases.yaml"), "dp: apps/v1/deployments", "dp: apps/v1/deployments\n  x"+strings.ReplaceAll(name, " ", "")+": v1/pods")
			})
			_, errs, err := syncOut(t, p, standard.SyncOptions{})
			if standard.ExitCodeOf(err) != standard.ExitSignature || !strings.HasPrefix(err.Error(), "표준 설정 서명 검증 실패: 커밋 "+bad) {
				t.Fatalf("got %v", err)
			}
			if sign != "" {
				// git's "Good ... signature" line must not be shown for a
				// key outside allowed_signers.
				if strings.Contains(errs, "Good") || !strings.Contains(errs, "서명 키(SHA256:") || !strings.Contains(errs, "허용 목록(allowed_signers)에 없습니다") {
					t.Errorf("unknown key stderr: %q", errs)
				}
			}
			if !strings.HasSuffix(err.Error(), "기존 설정 유지: "+good[:12]) {
				t.Errorf("suffix: %q", err.Error())
			}
			if !sameTree(cur, treeSums(t, p.StandardCurrent())) {
				t.Error("current/ changed after a signature failure")
			}
			noLeftovers(t, p)
		})
	}
}

func TestSyncApplyFailureRestoresPrevious(t *testing.T) {
	_, p := stdEnv(t)
	r := newStdRepo(t, "")
	mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})
	cur := treeSums(t, p.StandardCurrent())
	state := snapshotFile(p.StateFile())
	cfg := snapshotFile(p.UserConfig())
	kube := snapshotFile(p.Kubeconfig())
	r.commit("drop beta", func(dir string) {
		data := snapshotFile(filepath.Join(dir, "clusters.yaml"))
		i := strings.Index(data, "  - name: beta")
		if err := os.WriteFile(filepath.Join(dir, "clusters.yaml"), []byte(data[:i]), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(filepath.Join(dir, "k9s", "clusters", "beta"))
	})

	calls := 0
	restore := standard.SetApplyFuncForTest(func(hp home.Paths, o standard.ApplyOptions) (*standard.ApplyResult, error) {
		calls++
		if calls == 1 {
			// Write part of the new result, then fail.
			if _, err := standard.Apply(hp, o); err != nil {
				return nil, err
			}
			return nil, errors.New("injected apply failure")
		}
		return standard.Apply(hp, o)
	})
	t.Cleanup(restore)

	_, _, err := syncOut(t, p, standard.SyncOptions{Ref: "stable"})
	if standard.ExitCodeOf(err) != 1 || !strings.Contains(err.Error(), "injected apply failure") {
		t.Fatalf("got %v", err)
	}
	if calls != 2 {
		t.Errorf("apply calls = %d, want 2 (new, then previous)", calls)
	}
	if !sameTree(cur, treeSums(t, p.StandardCurrent())) {
		t.Error("current/ not restored")
	}
	if snapshotFile(p.StateFile()) != state || snapshotFile(p.UserConfig()) != cfg {
		t.Error("state.json or config.yaml changed")
	}
	if snapshotFile(p.Kubeconfig()) != kube {
		t.Error("kubeconfig not re-applied from the previous content")
	}
	noLeftovers(t, p)

	// When re-applying the previous content fails too, the message says so.
	calls = 0
	restore2 := standard.SetApplyFuncForTest(func(home.Paths, standard.ApplyOptions) (*standard.ApplyResult, error) {
		calls++
		return nil, errors.New("always fails")
	})
	t.Cleanup(restore2)
	_, _, err = syncOut(t, p, standard.SyncOptions{})
	// The same error of both applies is shown once.
	if err == nil || !strings.Contains(err.Error(), "이전 설정 재적용도 같은 오류로 실패했습니다") || strings.Count(err.Error(), "always fails") != 1 || !strings.Contains(err.Error(), "dkctl config apply") {
		t.Fatalf("got %v", err)
	}
}
