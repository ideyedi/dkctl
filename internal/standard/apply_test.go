// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"

	"github.com/ideyedi/dkctl/internal/kubeconfig"
)

func fakeExecutable(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "dkctl")
	prev := kubeconfig.ExecutableFunc
	kubeconfig.ExecutableFunc = func() (string, error) { return exe, nil }
	t.Cleanup(func() { kubeconfig.ExecutableFunc = prev })
	return exe
}

func TestApplyFixture(t *testing.T) {
	p := newHome(t)
	exe := fakeExecutable(t)
	installFixture(t, p, "c1")
	var stderr strings.Builder
	res, err := Apply(p, ApplyOptions{Stderr: &stderr})
	if err != nil {
		t.Fatalf("apply: %v (%s)", err, stderr.String())
	}
	if res.Clusters != 2 || res.K9sDir != p.K9sDir() {
		t.Errorf("%+v", res)
	}
	cfg, err := clientcmd.LoadFromFile(p.Kubeconfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"alpha-ro", "alpha-rw", "beta-ro"} {
		if cfg.Contexts[c] == nil {
			t.Errorf("missing context %s", c)
		}
	}
	if cfg.Contexts["beta-rw"] != nil {
		t.Error("beta has no rw access")
	}
	if u := cfg.AuthInfos["dkctl-alpha-rw"]; u == nil || u.Exec == nil || u.Exec.Command != exe {
		t.Errorf("exec user: %+v", u)
	}
	if _, err := os.Stat(filepath.Join(p.K9sDir(), "config.yaml")); err != nil {
		t.Errorf("k9s config.yaml not rendered: %v", err)
	}
	st, _ := LoadState(p)
	if st.AppliedAt.IsZero() {
		t.Error("appliedAt not updated")
	}
}

func TestApplyIntegrity(t *testing.T) {
	p := newHome(t)
	fakeExecutable(t)
	installFixture(t, p, "c1")
	writeFile(t, filepath.Join(p.StandardCurrent(), "k9s", "aliases.yaml"), "aliases:\n  x: v1/pods\n")
	writeFile(t, filepath.Join(p.StandardCurrent(), "extra.txt"), "x")
	_, err := Apply(p, ApplyOptions{})
	want := "표준 설정 파일이 동기화 이후 로컬에서 변경되었습니다: extra.txt, k9s/aliases.yaml. 'dkctl config sync'로 다시 받으세요."
	if err == nil || err.Error() != want || ExitCodeOf(err) != 1 {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(p.Kubeconfig()); !errors.Is(err, os.ErrNotExist) {
		t.Error("kubeconfig must not be written on integrity failure")
	}
}

func TestApplyRejectsSymlink(t *testing.T) {
	p := newHome(t)
	fakeExecutable(t)
	installFixture(t, p, "c1")
	target := filepath.Join(t.TempDir(), "secret")
	writeFile(t, target, "x")
	if err := os.Symlink(target, filepath.Join(p.StandardCurrent(), "k9s", "skins", "x.yaml")); err != nil {
		t.Skip(err)
	}
	_, err := Apply(p, ApplyOptions{})
	if err == nil || !strings.Contains(err.Error(), "심볼릭 링크") {
		t.Fatalf("got %v", err)
	}
}

func TestApplyNotSynced(t *testing.T) {
	p := newHome(t)
	if _, err := Apply(p, ApplyOptions{}); !errors.Is(err, ErrNotSynced) {
		t.Fatalf("got %v", err)
	}
}

func TestApplyK9sDirOverrideAndRenderFailure(t *testing.T) {
	p := newHome(t)
	fakeExecutable(t)
	installFixture(t, p, "c1")
	alt := filepath.Join(t.TempDir(), "k9s-alt")
	if _, err := Apply(p, ApplyOptions{K9sDir: alt}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(alt, "config.yaml")); err != nil {
		t.Errorf("override dir not used: %v", err)
	}
	prev := RenderK9s
	RenderK9s = func(K9sRenderInput) (*K9sRenderOutput, error) { return nil, errors.New("boom") }
	t.Cleanup(func() { RenderK9s = prev })
	if _, err := Apply(p, ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("got %v", err)
	}
}

func TestUserKubeconfigFiles(t *testing.T) {
	p := newHome(t)
	other := filepath.Join(t.TempDir(), "user")
	t.Setenv("KUBECONFIG", p.Kubeconfig()+string(os.PathListSeparator)+other)
	got := UserKubeconfigFiles(p)
	if len(got) != 1 || got[0] != other {
		t.Errorf("%v", got)
	}
	t.Setenv("KUBECONFIG", "")
	if got := UserKubeconfigFiles(p); len(got) != 0 {
		t.Errorf("no ~/.kube/config: %v", got)
	}
}

// TestApplyKeepsCurrentContextWithBrokenUserKubeconfig: an unreadable
// file in KUBECONFIG must not make apply reset a current-context that
// names a user context (6.1.3).
func TestApplyKeepsCurrentContextWithBrokenUserKubeconfig(t *testing.T) {
	for name, where := range map[string]string{"in readable file": "good", "in broken file": "broken"} {
		t.Run(name, func(t *testing.T) {
			p := newHome(t)
			fakeExecutable(t)
			installFixture(t, p, "c1")
			dir := t.TempDir()
			good := filepath.Join(dir, "config")
			broken := filepath.Join(dir, "broken.yaml")
			ctx := "apiVersion: v1\nkind: Config\ncontexts:\n- name: kind-dev\n  context:\n    cluster: c\n    user: u\n"
			other := "apiVersion: v1\nkind: Config\ncontexts:\n- name: other\n  context:\n    cluster: c\n    user: u\n"
			if where == "good" {
				writeFile(t, good, ctx)
			} else {
				writeFile(t, good, other)
			}
			writeFile(t, broken, "contexts: [\n")
			t.Setenv("KUBECONFIG", p.Kubeconfig()+string(os.PathListSeparator)+good+string(os.PathListSeparator)+broken)
			writeFile(t, p.Kubeconfig(), "apiVersion: v1\nkind: Config\ncurrent-context: kind-dev\n")
			var stderr strings.Builder
			if _, err := Apply(p, ApplyOptions{Stderr: &stderr}); err != nil {
				t.Fatalf("apply: %v (%s)", err, stderr.String())
			}
			cfg, err := clientcmd.LoadFromFile(p.Kubeconfig())
			if err != nil {
				t.Fatal(err)
			}
			if cfg.CurrentContext != "kind-dev" {
				t.Errorf("current-context reset to %q (%s)", cfg.CurrentContext, stderr.String())
			}
			if !strings.Contains(stderr.String(), "사용자 kubeconfig를 읽을 수 없어") {
				t.Errorf("missing warning: %q", stderr.String())
			}
		})
	}
}

func TestApplyWarnsUnknownProfileAndMarksAltDir(t *testing.T) {
	p := newHome(t)
	fakeExecutable(t)
	t.Setenv("DKCTL_EXTRA_ENDPOINT_HOSTS", "")
	installFixture(t, p, "c1")
	writeFile(t, p.UserConfig(), "profiles:\n  alpah:\n    ro: mine\n")
	alt := filepath.Join(t.TempDir(), "alt")
	var stderr strings.Builder
	res, err := Apply(p, ApplyOptions{K9sDir: alt, Stderr: &stderr})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), `경고: config.yaml profiles에 있는 클러스터가 카탈로그에 없습니다: "alpah" (사용 가능: alpha, beta)`) {
		t.Errorf("stderr: %s", stderr.String())
	}
	st, _ := LoadState(p)
	if n := K9sStaleNotices(p, res.K9sDir, st); n != nil {
		t.Errorf("freshly applied alternate dir reported stale: %v", n)
	}
}
