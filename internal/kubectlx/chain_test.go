// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package kubectlx

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/ideyedi/dkctl/internal/home"
)

func setupHome(t *testing.T) (home.Paths, string) {
	t.Helper()
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("USERPROFILE", uh)
	t.Setenv("HOMEDRIVE", "")
	t.Setenv("HOMEPATH", "")
	p := home.Paths{Root: filepath.Join(t.TempDir(), "dk")}
	return p, uh
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureKubeconfig(t *testing.T) {
	p, _ := setupHome(t)
	if err := EnsureKubeconfig(p); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p.Kubeconfig())
	if err != nil || string(b) != EmptyKubeconfig {
		t.Fatalf("content %q err %v", b, err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p.Kubeconfig())
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("perm %v", st.Mode().Perm())
		}
		st, _ = os.Stat(p.Root)
		if st.Mode().Perm() != 0o700 {
			t.Fatalf("dir perm %v", st.Mode().Perm())
		}
	}
	// Existing file is never overwritten.
	writeFile(t, p.Kubeconfig(), "custom")
	if err := EnsureKubeconfig(p); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p.Kubeconfig()); string(b) != "custom" {
		t.Fatalf("overwritten: %q", b)
	}
}

func TestHasKubeconfigFlag(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"get", "po"}, false},
		{[]string{"--kubeconfig", "x", "get"}, true},
		{[]string{"get", "--kubeconfig=x"}, true},
		{[]string{"get", "--", "--kubeconfig", "x"}, false},
		{[]string{"--kubeconfigx"}, false},
	}
	for _, c := range cases {
		if got := HasKubeconfigFlag(c.args); got != c.want {
			t.Errorf("HasKubeconfigFlag(%q)=%v", c.args, got)
		}
	}
}

func TestChainValueDefaultsToUserKubeconfigWhenExists(t *testing.T) {
	p, uh := setupHome(t)
	sep := string(os.PathListSeparator)
	if got := ChainValue(p, ""); got != p.Kubeconfig() {
		t.Fatalf("no user kubeconfig: %q", got)
	}
	user := filepath.Join(uh, ".kube", "config")
	writeFile(t, user, "apiVersion: v1\nkind: Config\n")
	if got := ChainValue(p, ""); got != p.Kubeconfig()+sep+user {
		t.Fatalf("chain %q", got)
	}
}

func TestChainValueExistingKubeconfig(t *testing.T) {
	p, uh := setupHome(t)
	sep := string(os.PathListSeparator)
	writeFile(t, filepath.Join(uh, ".kube", "config"), "x")
	a := filepath.Join(t.TempDir(), "a")
	b := filepath.Join(t.TempDir(), "b")
	writeFile(t, a, "x")
	writeFile(t, b, "x")
	missing := filepath.Join(t.TempDir(), "missing")
	existing := strings.Join([]string{a, missing, "", b, a}, sep)
	// ~/.kube/config is not added when KUBECONFIG is set; missing and
	// duplicate entries are dropped.
	if got := ChainValue(p, existing); got != strings.Join([]string{p.Kubeconfig(), a, b}, sep) {
		t.Fatalf("chain %q", got)
	}
	// dkctl kubeconfig already first: not duplicated.
	again := ChainValue(p, ChainValue(p, existing))
	if again != strings.Join([]string{p.Kubeconfig(), a, b}, sep) {
		t.Fatalf("not idempotent: %q", again)
	}
	// dkctl kubeconfig elsewhere in the list moves to the front.
	if got := ChainValue(p, a+sep+p.Kubeconfig()); got != p.Kubeconfig()+sep+a {
		t.Fatalf("chain %q", got)
	}
}

func TestApplyKubeconfigChain(t *testing.T) {
	p, uh := setupHome(t)
	sep := string(os.PathListSeparator)
	user := filepath.Join(uh, ".kube", "config")
	writeFile(t, user, "x")

	t.Setenv("KUBECONFIG", "")
	t.Setenv(EnvKubeconfigMode, "")
	if err := ApplyKubeconfigChain(p, []string{"get", "po"}); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("KUBECONFIG"); got != p.Kubeconfig()+sep+user {
		t.Fatalf("KUBECONFIG %q", got)
	}
	if _, err := os.Stat(p.Kubeconfig()); err != nil {
		t.Fatalf("dkctl kubeconfig not created: %v", err)
	}
}

func TestApplyKubeconfigChainSkipped(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		mode string
	}{
		"kubeconfig flag":  {[]string{"--kubeconfig", "/x", "get"}, ""},
		"kubeconfig= flag": {[]string{"get", "--kubeconfig=/x"}, ""},
		"passthrough mode": {[]string{"get"}, "passthrough"},
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := setupHome(t)
			t.Setenv("KUBECONFIG", "/orig")
			t.Setenv(EnvKubeconfigMode, tc.mode)
			if err := ApplyKubeconfigChain(p, tc.args); err != nil {
				t.Fatal(err)
			}
			if got := os.Getenv("KUBECONFIG"); got != "/orig" {
				t.Fatalf("KUBECONFIG changed to %q", got)
			}
			if _, err := os.Stat(p.Kubeconfig()); !os.IsNotExist(err) {
				t.Fatalf("dkctl kubeconfig should not be created: %v", err)
			}
		})
	}
}

// An unknown DKCTL_KUBECONFIG_MODE value is ignored (the chain is used) with
// one stderr warning per process; empty and "passthrough" do not warn.
func TestPassthroughUnknownModeWarnsOnce(t *testing.T) {
	var buf strings.Builder
	oldOut := modeWarnOut
	modeWarnOut = &buf
	t.Cleanup(func() { modeWarnOut = oldOut; modeWarnOnce = sync.Once{} })

	for _, tc := range []struct {
		mode string
		want bool
	}{{"", false}, {"passthrough", true}} {
		modeWarnOnce = sync.Once{}
		t.Setenv(EnvKubeconfigMode, tc.mode)
		if got := Passthrough(); got != tc.want || buf.Len() != 0 {
			t.Fatalf("%q: %v, warning %q", tc.mode, got, buf.String())
		}
	}

	modeWarnOnce = sync.Once{}
	t.Setenv(EnvKubeconfigMode, "Passthrough")
	for range 2 {
		if Passthrough() {
			t.Fatal("an unknown value must not enable passthrough")
		}
	}
	want := "경고: DKCTL_KUBECONFIG_MODE=\"Passthrough\" 값은 알 수 없어 무시하고 dkctl KUBECONFIG 체인을 씁니다(지원 값: passthrough)\n"
	if buf.String() != want {
		t.Fatalf("warning:\n%q\nwant\n%q", buf.String(), want)
	}

	// The chain is applied as without the variable, and no second warning.
	p, uh := setupHome(t)
	writeFile(t, filepath.Join(uh, ".kube", "config"), "x")
	t.Setenv("KUBECONFIG", "")
	if err := ApplyKubeconfigChain(p, []string{"get"}); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("KUBECONFIG"); !strings.HasPrefix(got, p.Kubeconfig()) {
		t.Fatalf("KUBECONFIG %q", got)
	}
	if buf.String() != want {
		t.Fatalf("warned more than once:\n%s", buf.String())
	}
}
