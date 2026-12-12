// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package kubectlx

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

type fakeDefault struct {
	lookups  []string
	execPath string
	execArgs []string
	execEnv  []string
}

func (f *fakeDefault) Lookup(name string) (string, bool) {
	f.lookups = append(f.lookups, name)
	return "/bin/kubectl-" + name, name == "hello"
}

func (f *fakeDefault) Execute(path string, args, env []string) error {
	f.execPath, f.execArgs, f.execEnv = path, args, env
	return nil
}

func TestPluginHandlerLookupDelegates(t *testing.T) {
	def := &fakeDefault{}
	h := NewPluginHandler(def, nil)
	if p, ok := h.Lookup("hello"); !ok || p != "/bin/kubectl-hello" {
		t.Fatalf("lookup %q %v", p, ok)
	}
	if _, ok := h.Lookup("nope"); ok {
		t.Fatal("nope found")
	}
}

func TestPluginEnvKubectlPath(t *testing.T) {
	withCaseInsensitive(t, runtime.GOOS == "windows")
	shimPath := filepath.Join("/h", "bin", "kubectl")
	var stderr bytes.Buffer
	ok := &PluginHandler{EnsureShim: func() (string, error) { return shimPath, nil }, Stderr: &stderr}

	// Added when absent.
	env := ok.PluginEnv([]string{"A=1"})
	if v, found := EnvGet(env, EnvKubectlPath); !found || v != shimPath {
		t.Fatalf("KUBECTL_PATH = %q %v", v, found)
	}
	// Replaced when upstream already set it (to the dkctl binary).
	env = ok.PluginEnv([]string{"KUBECTL_PATH=/usr/local/bin/dkctl", "A=1"})
	if v, _ := EnvGet(env, EnvKubectlPath); v != shimPath {
		t.Fatalf("KUBECTL_PATH = %q", v)
	}
	n := 0
	for _, e := range env {
		if strings.HasPrefix(e, "KUBECTL_PATH=") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("expected one KUBECTL_PATH, got %d", n)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected warning %q", stderr.String())
	}

	// Shim failure: warning on stderr and KUBECTL_PATH removed.
	stderr.Reset()
	bad := &PluginHandler{EnsureShim: func() (string, error) { return "", errors.New("boom") }, Stderr: &stderr}
	env = bad.PluginEnv([]string{"KUBECTL_PATH=/usr/local/bin/dkctl", "A=1"})
	if _, found := EnvGet(env, EnvKubectlPath); found {
		t.Fatalf("KUBECTL_PATH should be removed: %q", env)
	}
	if !strings.Contains(stderr.String(), "boom") || strings.Count(stderr.String(), "\n") != 1 {
		t.Fatalf("warning %q", stderr.String())
	}

	// No shim function: removed silently.
	none := &PluginHandler{Stderr: &stderr}
	if _, found := EnvGet(none.PluginEnv([]string{"KUBECTL_PATH=/x"}), EnvKubectlPath); found {
		t.Fatal("KUBECTL_PATH should be removed")
	}
}

func TestPluginHandlerUnixDelegatesWithRewrittenEnv(t *testing.T) {
	withCaseInsensitive(t, false)
	def := &fakeDefault{}
	h := NewPluginHandler(def, func() (string, error) { return "/h/bin/kubectl", nil })
	h.goos = "linux"
	if err := h.Execute("/bin/kubectl-hello", []string{"world", "--flag", "x"}, []string{"KUBECTL_PATH=/dk", "A=1"}); err != nil {
		t.Fatal(err)
	}
	if def.execPath != "/bin/kubectl-hello" || !reflect.DeepEqual(def.execArgs, []string{"world", "--flag", "x"}) {
		t.Fatalf("delegated %q %q", def.execPath, def.execArgs)
	}
	if v, _ := EnvGet(def.execEnv, EnvKubectlPath); v != "/h/bin/kubectl" {
		t.Fatalf("KUBECTL_PATH = %q", v)
	}
}

// buildFakePlugin builds a tiny Go program that writes its argv[1:] and
// KUBECTL_PATH to the file named by FAKE_PLUGIN_OUT and exits with
// FAKE_PLUGIN_EXIT.
func buildFakePlugin(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds a helper binary")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	code := `package main

import (
	"encoding/json"
	"os"
	"strconv"
)

func main() {
	b, _ := json.Marshal(map[string]any{"args": os.Args[1:], "kubectlPath": os.Getenv("KUBECTL_PATH")})
	_ = os.WriteFile(os.Getenv("FAKE_PLUGIN_OUT"), b, 0o600)
	c, _ := strconv.Atoi(os.Getenv("FAKE_PLUGIN_EXIT"))
	os.Exit(c)
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module fakeplugin\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "kubectl-hello")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake plugin: %v\n%s", err, out)
	}
	return bin
}

// The Windows branch runs the plugin as a child process and exits with the
// plugin's exit code. It is exercised on every OS through the goos field.
func TestPluginHandlerWindowsBranchPreservesExitCode(t *testing.T) {
	bin := buildFakePlugin(t)
	for _, code := range []int{0, 3} {
		out := filepath.Join(t.TempDir(), "out.json")
		var exited []int
		h := NewPluginHandler(&fakeDefault{}, func() (string, error) { return "/h/bin/kubectl.exe", nil })
		h.goos = "windows"
		h.exit = func(c int) { exited = append(exited, c) }
		env := EnvSet(EnvSet(os.Environ(), "FAKE_PLUGIN_OUT", out), "FAKE_PLUGIN_EXIT", strconv.Itoa(code))
		if err := h.Execute(bin, []string{"world", "--flag", "x"}, env); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !reflect.DeepEqual(exited, []int{code}) {
			t.Fatalf("exit codes %v want [%d]", exited, code)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if !strings.Contains(s, `"args":["world","--flag","x"]`) {
			t.Fatalf("argv %s", s)
		}
		if !strings.Contains(s, `"kubectlPath":"/h/bin/kubectl.exe"`) {
			t.Fatalf("KUBECTL_PATH %s", s)
		}
	}
}

func TestPluginHandlerWindowsBranchStartError(t *testing.T) {
	h := NewPluginHandler(&fakeDefault{}, nil)
	h.goos = "windows"
	h.exit = func(c int) { t.Fatalf("exit(%d) should not be called", c) }
	if err := h.Execute(filepath.Join(t.TempDir(), "does-not-exist"), nil, os.Environ()); err == nil {
		t.Fatal("expected error")
	}
}
