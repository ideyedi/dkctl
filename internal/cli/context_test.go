// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/eksauth"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
)

func testCatalog() *catalog.ClusterCatalog {
	return &catalog.ClusterCatalog{Clusters: []catalog.Cluster{
		{Name: "alpha", AccountID: "123456789012"},
		{Name: "beta"},
	}}
}

// A context name given instead of a cluster name gets the right command.
func TestLookupClusterSuggestsBaseName(t *testing.T) {
	cc := testCatalog()
	if c, err := lookupCluster(cc, "alpha", "use"); err != nil || c.Name != "alpha" {
		t.Fatalf("alpha: %v", err)
	}
	for _, c := range []struct {
		name, cmd, want string
	}{
		{"alpha-ro", "use", "클러스터 이름을 지정하세요: dkctl use alpha"},
		{"alpha-rw", "use", "클러스터 이름을 지정하세요: dkctl use alpha --rw"},
		{"beta-rw", "login", "클러스터 이름을 지정하세요: dkctl login beta --rw"},
	} {
		_, err := lookupCluster(cc, c.name, c.cmd)
		if err == nil || !strings.Contains(err.Error(), "카탈로그에 없는 클러스터입니다: \""+c.name+"\"") || !strings.HasSuffix(err.Error(), c.want) {
			t.Errorf("%s: %v, want suffix %q", c.name, err, c.want)
		}
	}
	if _, err := lookupCluster(cc, "gamma-ro", "use"); err == nil || strings.Contains(err.Error(), "dkctl use gamma") {
		t.Fatalf("unknown base must not be suggested: %v", err)
	}
}

// `dkctl use`/`dkctl login` without a cluster name explain themselves in
// Korean instead of cobra's "accepts 1 arg(s), received 0".
func TestClusterNameArgs(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"use"}, "클러스터 이름을 지정하세요: dkctl use <cluster> [--rw] (목록: dkctl clusters)"},
		{[]string{"login"}, "클러스터 이름을 지정하세요: dkctl login <cluster> [--rw] (목록: dkctl clusters)"},
		{[]string{"use", "a", "b"}, "클러스터 이름은 하나만 지정하세요: dkctl use <cluster> [--rw] (받은 인자: a b)"},
	} {
		_, errOut, code := run(t, c.args...)
		if code != 1 || !strings.Contains(errOut, c.want) || strings.Contains(errOut, "accepts") {
			t.Errorf("%v: code %d stderr %q", c.args, code, errOut)
		}
	}
	for _, name := range []string{"use", "login"} {
		cmd, _, err := NewRootCommand(&App{}).Find([]string{name})
		if err != nil || !strings.Contains(cmd.Example, "dkctl "+name+" alpha --rw") {
			t.Errorf("%s: missing Example (%v)", name, err)
		}
	}
}

func TestAccountMismatchWarning(t *testing.T) {
	cc := testCatalog()
	alpha, beta := cc.Find("alpha"), cc.Find("beta")
	if w := accountMismatchWarning(alpha, "123456789012"); w != "" {
		t.Fatalf("same account warned: %q", w)
	}
	if w := accountMismatchWarning(beta, "111122223333"); w != "" {
		t.Fatalf("catalog without accountId warned: %q", w)
	}
	if w := accountMismatchWarning(nil, "111122223333"); w != "" {
		t.Fatalf("unknown cluster warned: %q", w)
	}
	want := "경고: 클러스터 alpha의 계정(123456789012)과 인증된 계정(111122223333)이 다릅니다. 프로필 설정을 확인하세요."
	if w := accountMismatchWarning(alpha, "111122223333"); w != want {
		t.Fatalf("got %q", w)
	}
}

// `dkctl cache clear` must not report success when cache/ is a symlink:
// only the link would go and the tokens would stay in its target.
func TestCacheClearSymlinkedCacheDir(t *testing.T) {
	h := filepath.Join(t.TempDir(), "dkctl")
	t.Setenv("DKCTL_HOME", h)
	p := home.Paths{Root: h}
	target := filepath.Join(t.TempDir(), "elsewhere")
	tok := filepath.Join(target, "eks", "x.json")
	if err := os.MkdirAll(filepath.Dir(tok), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tok, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.CacheDir()); err != nil {
		t.Skipf("symlink: %v", err)
	}
	out, errOut, code := run(t, "cache", "clear")
	if code != 1 || strings.Contains(out, "삭제했습니다") || !strings.Contains(errOut, "심볼릭 링크라 지우지 않았습니다") {
		t.Fatalf("code %d stdout %q stderr %q", code, out, errOut)
	}
	if _, err := os.Stat(tok); err != nil {
		t.Fatal("token in the link target must stay untouched")
	}
}

// Same for a symlinked cache/eks: removing the link alone would leave the
// tokens in its target, so `dkctl cache clear` must fail.
func TestCacheClearSymlinkedEKSCacheDir(t *testing.T) {
	h := filepath.Join(t.TempDir(), "dkctl")
	t.Setenv("DKCTL_HOME", h)
	p := home.Paths{Root: h}
	target := filepath.Join(t.TempDir(), "elsewhere")
	tok := filepath.Join(target, "x.json")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tok, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.CacheDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.EKSCacheDir()); err != nil {
		t.Skipf("symlink: %v", err)
	}
	out, errOut, code := run(t, "cache", "clear")
	if code != 1 || strings.Contains(out, "삭제했습니다") || !strings.Contains(errOut, "심볼릭 링크라 지우지 않았습니다: "+p.EKSCacheDir()) {
		t.Fatalf("code %d stdout %q stderr %q", code, out, errOut)
	}
	if _, err := os.Stat(tok); err != nil {
		t.Fatal("token in the link target must stay untouched")
	}
}

// `dkctl use` on an unparseable dkctl kubeconfig gives the recovery hint
// (in words, with the quoted paths) and leaves the file alone.
func TestSetCurrentContextParseErrorHint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "my home", "kubeconfig")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{{{"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := setCurrentContext(path, "alpha-ro")
	if err == nil || !strings.HasSuffix(err.Error(), kubeconfig.RecoveryHint(path)) || strings.Contains(err.Error(), "'mv ") {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "{{{" {
		t.Fatalf("file changed: %q", b)
	}
}

// An empty --cluster= must not fall back to clearing every cache.
func TestCacheClearEmptyCluster(t *testing.T) {
	h := filepath.Join(t.TempDir(), "dkctl")
	t.Setenv("DKCTL_HOME", h)
	p := home.Paths{Root: h}
	tok := filepath.Join(p.EKSCacheDir(), "x.json")
	if err := os.MkdirAll(p.EKSCacheDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tok, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--cluster="}, {"--cluster", "  "}} {
		out, errOut, code := run(t, append([]string{"cache", "clear"}, args...)...)
		if code != 1 || out != "" || !strings.Contains(errOut, "--cluster 값이 비어 있습니다. 클러스터 이름을 지정하세요(목록: dkctl clusters)") {
			t.Fatalf("%q: code %d stdout %q stderr %q", args, code, out, errOut)
		}
		if _, err := os.Stat(tok); err != nil {
			t.Fatalf("%q: cache removed", args)
		}
	}
}

// Symlinks in place of cache files are reported apart and not counted
// as removed cache files.
func TestCacheClearClusterReportsSymlinks(t *testing.T) {
	h := filepath.Join(t.TempDir(), "dkctl")
	t.Setenv("DKCTL_HOME", h)
	p := home.Paths{Root: h}
	tgt := eksauth.CacheTarget{Profile: "dkctl-alpha-ro", EKSName: "alpha-eks", Region: "us-east-1"}
	old := ClusterCacheTargetsFunc
	ClusterCacheTargetsFunc = func(*App, string) ([]eksauth.CacheTarget, error) { return []eksauth.CacheTarget{tgt}, nil }
	t.Cleanup(func() { ClusterCacheTargetsFunc = old })
	if err := os.MkdirAll(p.EKSCacheDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "tok.json")
	if err := os.WriteFile(elsewhere, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := eksauth.TokenCachePath(p, tgt.Profile, tgt.EKSName, tgt.Region)
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	out, errOut, code := run(t, "cache", "clear", "--cluster", "alpha")
	if code != 0 || out != "클러스터 'alpha'에 삭제할 캐시 파일이 없습니다.\n" {
		t.Fatalf("code %d stdout %q stderr %q", code, out, errOut)
	}
	if !strings.Contains(errOut, "경고: 캐시 파일 자리에 있던 심볼릭 링크 1개를 지웠습니다.") || !strings.Contains(errOut, "  "+link+" -> "+elsewhere+"\n") {
		t.Fatalf("stderr %q", errOut)
	}
	if _, err := os.Stat(elsewhere); err != nil {
		t.Fatal("link target removed")
	}
}

// An unsupported -o value is worded like the other flag errors and points
// at the command help.
func TestClustersInvalidOutput(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	out, errOut, code := run(t, "clusters", "-o", "yaml")
	want := `-o 플래그 값이 올바르지 않습니다: "yaml" (table, json 중 하나를 지정하세요). 'dkctl clusters --help'로 사용법을 확인하세요`
	if code != 1 || out != "" || !strings.Contains(errOut, want) {
		t.Fatalf("code %d stdout %q stderr %q", code, out, errOut)
	}
}
