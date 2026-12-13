// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package kubectlx

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"k8s.io/cli-runtime/pkg/genericclioptions"
)

func TestRawEffective(t *testing.T) {
	cases := []struct {
		args []string
		want Effective
	}{
		{nil, Effective{}},
		{[]string{"get", "po", "--context", "a-rw", "--user=dkctl-a-rw", "--kubeconfig", "/k"}, Effective{Kubeconfig: "/k", Context: "a-rw", User: "dkctl-a-rw"}},
		{[]string{"--context=a", "hello", "--context", "b"}, Effective{Context: "b"}},
		{[]string{"hello", "--", "--context", "x"}, Effective{}},
		{[]string{"--context"}, Effective{}},
	}
	for _, c := range cases {
		if got := rawEffective(c.args); got != c.want {
			t.Errorf("rawEffective(%q)=%+v want %+v", c.args, got, c.want)
		}
	}
}

func TestConfigFlagsEffective(t *testing.T) {
	cf := genericclioptions.NewConfigFlags(true)
	if got := configFlagsEffective(cf); got != (Effective{}) {
		t.Fatalf("unset: %+v", got)
	}
	*cf.Context, *cf.AuthInfoName, *cf.KubeConfig = "c", "u", "/k"
	if got := configFlagsEffective(cf); got != (Effective{Kubeconfig: "/k", Context: "c", User: "u"}) {
		t.Fatalf("set: %+v", got)
	}
	if got := configFlagsEffective(&genericclioptions.ConfigFlags{}); got != (Effective{}) {
		t.Fatalf("nil fields: %+v", got)
	}
}

func runCaptureStderr(t *testing.T, f func()) string {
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

// printFatal prints the message like upstream (newline added once) and then
// the hint lines.
func TestPrintFatal(t *testing.T) {
	cases := []struct {
		msg   string
		hints []string
		want  string
	}{
		{"error: x", nil, "error: x\n"},
		{"error: x\n", []string{"hint"}, "error: x\nhint\n"},
		{"", []string{"hint"}, ""},
	}
	for _, c := range cases {
		if got := runCaptureStderr(t, func() { printFatal(c.msg, c.hints) }); got != c.want {
			t.Errorf("printFatal(%q, %q) = %q want %q", c.msg, c.hints, got, c.want)
		}
	}
}

func TestPluginHandlerBeforeExecute(t *testing.T) {
	def := &fakeDefault{}
	h := NewPluginHandler(def, nil)
	h.goos = "linux"
	called := 0
	h.BeforeExecute = func() {
		called++
		if def.execPath != "" {
			t.Error("BeforeExecute ran after the plugin")
		}
	}
	if err := h.Execute("/bin/kubectl-hello", nil, nil); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("BeforeExecute called %d times", called)
	}
}

// Without a usable dkctl home kubectl keeps upstream's cache location,
// which the fallback warning names: --cache-dir, $KUBECACHEDIR, or
// <home>/.kube/cache, which is relative when there is no home at all.
func TestFallbackCacheDir(t *testing.T) {
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("USERPROFILE", uh)
	t.Setenv("HOMEDRIVE", "")
	t.Setenv("HOMEPATH", "")
	t.Setenv("KUBECACHEDIR", "")
	def := filepath.Join(uh, ".kube", "cache")
	if got := fallbackCacheDir([]string{"get", "ns"}); got != def {
		t.Fatalf("default: %q want %q", got, def)
	}
	if got := describeCacheDir(def); got != def {
		t.Fatalf("describe absolute: %q", got)
	}
	t.Setenv("KUBECACHEDIR", "/kc")
	if got := fallbackCacheDir([]string{"get"}); got != "/kc" {
		t.Fatalf("KUBECACHEDIR: %q", got)
	}
	if got := fallbackCacheDir([]string{"get", "--cache-dir", "/cd"}); got != "/cd" {
		t.Fatalf("--cache-dir: %q", got)
	}
	if runtime.GOOS != "windows" {
		t.Setenv("KUBECACHEDIR", "")
		t.Setenv("HOME", "")
		rel := filepath.Join(".kube", "cache")
		if got := fallbackCacheDir(nil); got != rel {
			t.Fatalf("no HOME: %q", got)
		}
		if got := describeCacheDir(rel); got != rel+" (현재 디렉터리 기준)" {
			t.Fatalf("describe relative: %q", got)
		}
	}
}
