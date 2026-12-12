// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/kubectlx"
)

// chainEnv isolates the user home and the dkctl home. The dkctl kubeconfig
// is the dkctl fixture with current-context demo-rw; ~/.kube/config is the
// user fixture (current-context user-ctx).
type chainEnv struct {
	p        home.Paths
	userHome string
	userKube string // ~/.kube/config
	other    string // another user kubeconfig, outside ~/.kube
}

func newChainEnv(t *testing.T) chainEnv {
	t.Helper()
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("USERPROFILE", uh)
	t.Setenv("HOMEDRIVE", "")
	t.Setenv("HOMEPATH", "")
	t.Setenv("KUBECONFIG", "")
	t.Setenv(kubectlx.EnvKubeconfigMode, "")
	p := home.Paths{Root: filepath.Join(uh, ".dkctl")}

	fixtures := filepath.Join("..", "..", "test", "testdata", "kubeconfig")
	dk, err := os.ReadFile(filepath.Join(fixtures, "dkctl-sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	user, err := os.ReadFile(filepath.Join(fixtures, "user-sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dk = []byte(strings.Replace(string(dk), "current-context: demo-ro", "current-context: demo-rw", 1))
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(p.Kubeconfig(), dk)
	e := chainEnv{
		p:        p,
		userHome: uh,
		userKube: filepath.Join(uh, ".kube", "config"),
		other:    filepath.Join(uh, "other.yaml"),
	}
	write(e.userKube, user)
	write(e.other, user)
	return e
}

func TestChainFiles(t *testing.T) {
	sep := string(os.PathListSeparator)
	cases := []struct {
		name        string
		kubeconfig  func(e chainEnv) string
		passthrough bool
		args        func(e chainEnv) []string
		want        func(e chainEnv) []string
	}{
		{
			name: "unset: dkctl kubeconfig then ~/.kube/config",
			want: func(e chainEnv) []string { return []string{e.p.Kubeconfig(), e.userKube} },
		},
		{
			name:       "user KUBECONFIG: dkctl kubeconfig is prepended",
			kubeconfig: func(e chainEnv) string { return e.userKube },
			want:       func(e chainEnv) []string { return []string{e.p.Kubeconfig(), e.userKube} },
		},
		{
			name:       "user KUBECONFIG: missing entries dropped like kubectl",
			kubeconfig: func(e chainEnv) string { return e.other + sep + filepath.Join(e.userHome, "missing") },
			want:       func(e chainEnv) []string { return []string{e.p.Kubeconfig(), e.other} },
		},
		{
			name:       "already chained: no duplicate",
			kubeconfig: func(e chainEnv) string { return e.p.Kubeconfig() + sep + e.userKube },
			want:       func(e chainEnv) []string { return []string{e.p.Kubeconfig(), e.userKube} },
		},
		{
			name:        "passthrough, unset: only ~/.kube/config",
			passthrough: true,
			want:        func(e chainEnv) []string { return []string{e.userKube} },
		},
		{
			name:        "passthrough, KUBECONFIG set: used as is",
			passthrough: true,
			kubeconfig:  func(e chainEnv) string { return e.other },
			want:        func(e chainEnv) []string { return []string{e.other} },
		},
		{
			name: "--kubeconfig wins",
			args: func(e chainEnv) []string { return []string{"get", "pods", "--kubeconfig=" + e.other} },
			want: func(e chainEnv) []string { return []string{e.other} },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newChainEnv(t)
			if tc.kubeconfig != nil {
				t.Setenv("KUBECONFIG", tc.kubeconfig(e))
			}
			if tc.passthrough {
				t.Setenv(kubectlx.EnvKubeconfigMode, "passthrough")
			}
			var args []string
			if tc.args != nil {
				args = tc.args(e)
			}
			want := tc.want(e)
			if got := chainFiles(e.p, args); !reflect.DeepEqual(got, want) {
				t.Fatalf("plain process:\n got %v\nwant %v", got, want)
			}

			// After kubectlx.ApplyKubeconfigChain (the dkctl kubectl and tui
			// processes) the answer is the same, and it is what kubectl uses.
			if err := kubectlx.ApplyKubeconfigChain(e.p, args); err != nil {
				t.Fatal(err)
			}
			if got := chainFiles(e.p, args); !reflect.DeepEqual(got, want) {
				t.Fatalf("after chain:\n got %v\nwant %v", got, want)
			}
			if !tc.passthrough && tc.args == nil {
				if kc := filepath.SplitList(os.Getenv("KUBECONFIG")); !reflect.DeepEqual(kc, want) {
					t.Fatalf("kubectl KUBECONFIG %v, chainFiles %v", kc, want)
				}
			}
		})
	}
}

// With the user's shell KUBECONFIG set, plain dkctl commands (clusters,
// doctor, auth whoami) still see the dkctl current-context and contexts.
func TestChainFilesSeesDkctlContextsWithUserKUBECONFIG(t *testing.T) {
	e := newChainEnv(t)
	t.Setenv("KUBECONFIG", e.userKube)

	a, err := kubeconfig.ActiveContext(chainFiles(e.p, nil), "")
	if err != nil {
		t.Fatal(err)
	}
	if a.Context != "demo-rw" || !a.RW || !a.Dkctl {
		t.Fatalf("active %+v", a)
	}
	for _, name := range []string{"", "demo-ro"} {
		tg, err := contextTarget(chainFiles(e.p, nil), name)
		if err != nil {
			t.Fatalf("contextTarget(%q): %v", name, err)
		}
		if tg.Cluster != "demo" || tg.EKSName != "demo" {
			t.Fatalf("target %+v", tg)
		}
	}

	found := false
	for _, r := range runDoctor(&cobra.Command{}, testDoctorEnv(t, e.p, "linux", nil)) {
		if r.Name == "current-context" && r.Level == levelWarn && strings.Contains(r.Msg, "demo-rw") {
			found = true
		}
	}
	if !found {
		t.Fatal("doctor rw current-context warning missing")
	}
}

// In passthrough mode the effective context is the one kubectl/k9s use
// (~/.kube/config), not the dkctl current-context.
func TestEffectiveContextPassthrough(t *testing.T) {
	e := newChainEnv(t)
	t.Setenv(kubectlx.EnvKubeconfigMode, "passthrough")
	name, dk, rw, err := effectiveContext(e.p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if name != "user-ctx" || dk || rw {
		t.Fatalf("got %q dkctl=%v rw=%v", name, dk, rw)
	}
}
