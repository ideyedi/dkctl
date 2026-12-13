// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"io"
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
	// The rw context (here the current one) asks for 'dkctl login demo
	// --rw' in its hints, the ro context for 'dkctl login demo'.
	for name, rw := range map[string]bool{"": true, "demo-rw": true, "demo-ro": false} {
		tg, err := contextTarget(chainFiles(e.p, nil), name)
		if err != nil {
			t.Fatalf("contextTarget(%q): %v", name, err)
		}
		if tg.Cluster != "demo" || tg.EKSName != "demo" || tg.Request.Cluster != "demo" || tg.RW != rw {
			t.Fatalf("contextTarget(%q): target %+v", name, tg)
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

// activeCaptureStderr runs f with os.Stderr redirected and returns what it wrote.
func activeCaptureStderr(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = old }()
	f()
	_ = w.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The rw indicator follows kubectl's effective selection (after kuberc and
// --user), and decides from the resolved user, not the context name.
func TestKubectlRWIndicatorEffectiveSelection(t *testing.T) {
	e := newChainEnv(t) // dkctl current-context demo-rw
	old := stderrIsTerminal
	t.Cleanup(func() { stderrIsTerminal = old })
	stderrIsTerminal = func() bool { return true }

	cases := []struct {
		name string
		eff  kubectlx.Effective
		want string
	}{
		{"current-context rw", kubectlx.Effective{}, "[rw] demo-rw\n"},
		{"context ro (e.g. kuberc alias)", kubectlx.Effective{Context: "demo-ro"}, ""},
		{"--user rw on a ro context", kubectlx.Effective{Context: "demo-ro", User: "dkctl-demo-rw"}, "[rw] demo-ro (user dkctl-demo-rw)\n"},
		{"--user ro on the rw context", kubectlx.Effective{User: "dkctl-demo-ro"}, ""},
		{"--user unknown", kubectlx.Effective{Context: "demo-ro", User: "dkctl-nope-rw"}, ""},
		{"user context", kubectlx.Effective{Context: "user-ctx"}, ""},
		{"--kubeconfig without dkctl contexts", kubectlx.Effective{Kubeconfig: e.other}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := activeCaptureStderr(t, func() { kubectlRWIndicator(e.p, []string{"get", "ns"}, tc.eff) })
			if got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}

	stderrIsTerminal = func() bool { return false }
	if got := activeCaptureStderr(t, func() { kubectlRWIndicator(e.p, nil, kubectlx.Effective{}) }); got != "" {
		t.Fatalf("not a terminal: %q", got)
	}
}

// A missing exec command of a dkctl user gets a 'dkctl config apply' hint;
// other failures and user contexts do not.
func TestKubectlMissingExecHint(t *testing.T) {
	e := newChainEnv(t)
	const unixMsg = "Unable to connect to the server: getting credentials: exec: fork/exec /old/dkctl: no such file or directory"
	const notFound = "Unable to connect to the server: getting credentials: exec: executable C:\\old\\dkctl.exe not found\n\nIt looks like ..."
	const exitMsg = "Unable to connect to the server: getting credentials: exec: executable /x/dkctl failed with exit code 1"
	cases := []struct {
		msg  string
		eff  kubectlx.Effective
		want bool
	}{
		{unixMsg, kubectlx.Effective{}, true},
		{notFound, kubectlx.Effective{Context: "demo-ro"}, true},
		{unixMsg, kubectlx.Effective{Context: "user-ctx"}, false},
		{exitMsg, kubectlx.Effective{}, false},
		{"error: no such file or directory", kubectlx.Effective{}, false},
	}
	for _, c := range cases {
		got := kubectlMissingExecHint(e.p, nil, c.eff, c.msg)
		if (got != "") != c.want {
			t.Errorf("%q %+v: %q", c.msg, c.eff, got)
		}
		if got != "" && !strings.Contains(got, "'dkctl config apply'") {
			t.Errorf("hint: %q", got)
		}
	}
}

// whoami on a context that does not exist says so and lists the dkctl
// contexts, instead of "not a dkctl context".
func TestContextTargetMissingContext(t *testing.T) {
	e := newChainEnv(t)
	_, err := contextTarget(chainFiles(e.p, nil), "nope")
	if err == nil || !strings.Contains(err.Error(), `kubeconfig에 없는 컨텍스트입니다: "nope".`) || !strings.Contains(err.Error(), "demo-ro, demo-rw") || strings.Contains(err.Error(), "user-ctx") {
		t.Fatalf("got %v", err)
	}
	if _, err := contextTarget(chainFiles(e.p, nil), "user-ctx"); err == nil || !strings.Contains(err.Error(), `dkctl이 만든 컨텍스트가 아닙니다: "user-ctx"`) {
		t.Fatalf("user context: %v", err)
	}
	if _, err := contextTarget([]string{e.other}, "nope"); err == nil || !strings.Contains(err.Error(), `kubeconfig에 없는 컨텍스트입니다: "nope". dkctl 컨텍스트도 아직 없습니다`) || !strings.Contains(err.Error(), "dkctl config sync") {
		t.Fatalf("no dkctl contexts: %v", err)
	}
}

// preAuth (tui) on an rw context that needs MFA without a terminal points
// to 'dkctl login demo --rw', which refreshes the rw profile.
func TestPreAuthRWContextLoginHint(t *testing.T) {
	e := newChainEnv(t)
	aws := filepath.Join(e.userHome, ".aws")
	if err := os.MkdirAll(aws, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := "[profile base]\nregion = us-east-1\n\n" +
		"[profile demo-rw]\nrole_arn = arn:aws:iam::111122223333:role/demo-rw\nsource_profile = base\nmfa_serial = arn:aws:iam::111122223333:mfa/example-user\n\n" +
		"[profile demo-ro]\nrole_arn = arn:aws:iam::111122223333:role/demo-ro\nsource_profile = base\nmfa_serial = arn:aws:iam::111122223333:mfa/example-user\n"
	creds := "[base]\naws_access_key_id = AKIAIOSFODNN7EXAMPLE\naws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY\n" //nolint:gosec // documentation example values
	for name, body := range map[string]string{"config": cfg, "credentials": creds} {
		if err := os.WriteFile(filepath.Join(aws, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(aws, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(aws, "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_ENDPOINT_URL_STS", "http://127.0.0.1:1")
	t.Setenv("DKCTL_NONINTERACTIVE", "1")
	t.Setenv("DKCTL_HOME", e.p.Root)

	for ctx, want := range map[string]string{"demo-rw": "'dkctl login demo --rw'", "demo-ro": "'dkctl login demo'"} {
		err := preAuth(e.p, io.Discard, chainFiles(e.p, nil), ctx)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", ctx, err, want)
		}
	}
}
