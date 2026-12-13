// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/ideyedi/dkctl/test/testenv"
)

// kcHelloPluginSource is a cross-platform kubectl plugin that prints its
// argv[1:] and KUBECTL_PATH as JSON and exits with $HELLO_EXIT.
const kcHelloPluginSource = `package main

import (
	"encoding/json"
	"os"
	"strconv"
)

func main() {
	args := os.Args[1:]
	if args == nil {
		args = []string{}
	}
	b, _ := json.Marshal(map[string]any{"args": args, "kubectlPath": os.Getenv("KUBECTL_PATH")})
	os.Stdout.Write(append(b, '\n'))
	c, _ := strconv.Atoi(os.Getenv("HELLO_EXIT"))
	os.Exit(c)
}
`

type kcHelloOut struct {
	Args        []string `json:"args"`
	KubectlPath string   `json:"kubectlPath"`
}

func kcParseHello(t *testing.T, r testenv.Result) kcHelloOut {
	t.Helper()
	var h kcHelloOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(r.Stdout)), &h); err != nil {
		t.Fatalf("plugin output is not JSON: %v\n%s", err, r.Combined())
	}
	return h
}

func kcInstallHelloPlugin(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	testenv.BuildGoProgram(t, dir, "kubectl-hello", kcHelloPluginSource)
	testenv.PrependPath(t, dir)
}

func kcShimPath(e *testenv.Env) string {
	return filepath.Join(e.DkctlHome, "bin", testenv.ExeName("kubectl"))
}

// Plugin argv excludes argv[0], exit codes are preserved, and KUBECTL_PATH
// is the kubectl shim (spec 5.2.2).
func TestKubectlPluginArgvExitCodeAndKubectlPath(t *testing.T) {
	e := testenv.New(t)
	e.AssertUntouched()
	bin := dkctlBin(t)
	kcInstallHelloPlugin(t)

	for _, code := range []int{0, 3} {
		t.Run(fmt.Sprintf("exit%d", code), func(t *testing.T) {
			r := e.RunCmd(bin, []string{"kubectl", "hello", "world", "--flag", "x"}, fmt.Sprintf("HELLO_EXIT=%d", code))
			if r.Code != code {
				t.Fatalf("exit code %d want %d\n%s", r.Code, code, r.Combined())
			}
			h := kcParseHello(t, r)
			if !reflect.DeepEqual(h.Args, []string{"world", "--flag", "x"}) {
				t.Fatalf("plugin argv %q", h.Args)
			}
			if h.KubectlPath != kcShimPath(e) {
				t.Fatalf("KUBECTL_PATH %q want %q", h.KubectlPath, kcShimPath(e))
			}
			if _, err := os.Lstat(h.KubectlPath); err != nil {
				t.Fatalf("shim missing: %v", err)
			}
		})
	}

	// KUBECTL_PATH works for calling back into kubectl.
	r := e.Run(kcShimPath(e), "version", "--client")
	if r.Code != 0 || !strings.Contains(r.Stdout, "v1.37.4") {
		t.Fatalf("$KUBECTL_PATH version --client:\n%s", r.Combined())
	}
	// An upstream KUBECTL_PATH from the caller's environment is replaced.
	r = e.RunCmd(bin, []string{"kubectl", "hello"}, "KUBECTL_PATH=/somewhere/else")
	if h := kcParseHello(t, r); h.KubectlPath != kcShimPath(e) || len(h.Args) != 0 {
		t.Fatalf("plugin saw %+v", h)
	}
}

func TestKubectlArgv0Dispatch(t *testing.T) {
	e := testenv.New(t)
	e.AssertUntouched()
	bin := dkctlBin(t)
	dir := t.TempDir()
	kubectl := filepath.Join(dir, testenv.ExeName("kubectl"))
	if runtime.GOOS == "windows" {
		testenv.CopyFile(t, bin, kubectl)
	} else if err := os.Symlink(bin, kubectl); err != nil {
		t.Fatal(err)
	}
	r := e.Run(kubectl, "version", "--client")
	if r.Code != 0 || !strings.Contains(r.Stdout, "Client Version: v1.37.4") {
		t.Fatalf("kubectl version --client:\n%s", r.Combined())
	}
	r = e.Run(kubectl, "version", "--client", "-o", "json")
	if !strings.Contains(r.Stdout, `"gitVersion": "v1.37.4"`) {
		t.Fatalf("json:\n%s", r.Combined())
	}
	// dkctl subcommands are not reachable under the kubectl name.
	if r := e.Run(kubectl, "doctor"); r.Code == 0 {
		t.Fatalf("kubectl doctor should fail:\n%s", r.Combined())
	}
}

// A shim whose source changed prints the staleness hint on stderr only.
func TestKubectlShimStaleWarning(t *testing.T) {
	e := testenv.New(t)
	e.AssertUntouched()
	src := filepath.Join(t.TempDir(), testenv.ExeName("dkctl"))
	testenv.CopyFile(t, dkctlBin(t), src)
	if r := e.Run(src, "shim", "install"); r.Code != 0 {
		t.Fatalf("shim install:\n%s", r.Combined())
	}
	r := e.Run(kcShimPath(e), "version", "--client")
	if r.Code != 0 || strings.Contains(r.Stderr, "shim") {
		t.Fatalf("fresh shim:\n%s", r.Combined())
	}
	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(src, future, future); err != nil {
		t.Fatal(err)
	}
	r = e.Run(kcShimPath(e), "version", "--client")
	if r.Code != 0 || !strings.Contains(r.Stdout, "v1.37.4") {
		t.Fatalf("stale shim run:\n%s", r.Combined())
	}
	if !strings.Contains(r.Stderr, "dkctl shim install") || strings.Contains(r.Stdout, "shim") {
		t.Fatalf("stale hint missing or on stdout:\n%s", r.Combined())
	}
	if r := e.Run(src, "shim", "uninstall"); r.Code != 0 {
		t.Fatalf("shim uninstall:\n%s", r.Combined())
	}
	if _, err := os.Lstat(kcShimPath(e)); !os.IsNotExist(err) {
		t.Fatalf("shim still present: %v", err)
	}
}

func TestKubectlCompletionDelegation(t *testing.T) {
	e := testenv.New(t)
	e.AssertUntouched()
	bin := dkctlBin(t)
	for _, cmd := range []string{"__complete", "__completeNoDesc"} {
		r := e.Run(bin, cmd, "kubectl", "con")
		if r.Code != 0 {
			t.Fatalf("%s:\n%s", cmd, r.Combined())
		}
		if !regexp.MustCompile(`(?m)^config(\t|$)`).MatchString(r.Stdout) {
			t.Fatalf("%s: no config candidate:\n%s", cmd, r.Stdout)
		}
		if !regexp.MustCompile(`(?m)^:[0-9]+$`).MatchString(r.Stdout) {
			t.Fatalf("%s: no directive line:\n%s", cmd, r.Stdout)
		}
	}
	// dkctl's own completion still works and lists the kubectl placeholder.
	r := e.Run(bin, "__complete", "")
	if !regexp.MustCompile(`(?m)^kubectl(\t|$)`).MatchString(r.Stdout) {
		t.Fatalf("dkctl completion:\n%s", r.Combined())
	}
}

// dkctl global flags before "kubectl" are consumed by dkctl (spec 5.1).
func TestKubectlGlobalFlagsBeforeKubectl(t *testing.T) {
	e := testenv.New(t)
	e.AssertUntouched()
	bin := dkctlBin(t)
	other := filepath.Join(t.TempDir(), "other home")

	for _, args := range [][]string{
		{"--home", other, "kubectl", "version", "--client"},
		{"--home=" + other, "--log-level=debug", "kubectl", "version", "--client"},
		{"--log-level", "error", "--home", other, "kubectl", "version", "--client"},
	} {
		r := e.Run(bin, args...)
		if r.Code != 0 || !strings.Contains(r.Stdout, "v1.37.4") {
			t.Fatalf("%q:\n%s", args, r.Combined())
		}
	}
	if _, err := os.Stat(filepath.Join(other, "kubeconfig")); err != nil {
		t.Fatalf("--home not applied (no dkctl kubeconfig in it): %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.DkctlHome, "kubeconfig")); !os.IsNotExist(err) {
		t.Fatalf("DKCTL_HOME used despite --home: %v", err)
	}
	// Global flags after "kubectl" belong to kubectl (unknown flag there).
	if r := e.Run(bin, "kubectl", "--home", other, "version", "--client"); r.Code == 0 {
		t.Fatalf("--home after kubectl should be rejected by kubectl:\n%s", r.Combined())
	}
	for _, args := range [][]string{{"--home"}, {"--home=", "version"}, {"--home=", "kubectl", "version"}, {"--log-level", "bogus", "kubectl", "version"}} {
		if r := e.Run(bin, args...); r.Code != 1 {
			t.Fatalf("%q: exit %d want 1\n%s", args, r.Code, r.Combined())
		}
	}
}

func TestKubectlKuberc(t *testing.T) {
	e := testenv.New(t)
	testenv.WriteFile(t, e.Kuberc, `apiVersion: kubectl.config.k8s.io/v1beta1
kind: Preference
defaults:
  - command: version
    options:
      - name: client
        default: "true"
aliases:
  - name: cver
    command: version
    options:
      - name: client
        default: "true"
      - name: output
        default: json
`)
	e.AssertUntouched()
	bin := dkctlBin(t)

	// Default flag: plain "version" behaves like "version --client" (no
	// server contact, so no error from the unreachable user cluster).
	r := e.Run(bin, "kubectl", "version")
	if r.Code != 0 || !strings.Contains(r.Stdout, "Client Version: v1.37.4") || strings.Contains(r.Stdout, "Server Version") {
		t.Fatalf("kuberc default:\n%s", r.Combined())
	}
	// Alias with its own option defaults (--client, -o json).
	r = e.Run(bin, "kubectl", "cver")
	if r.Code != 0 || !strings.Contains(r.Stdout, `"gitVersion": "v1.37.4"`) {
		t.Fatalf("kuberc alias:\n%s", r.Combined())
	}
	// Same through the argv[0] shim path.
	r = e.Run(bin, "shim", "install")
	if r.Code != 0 {
		t.Fatalf("shim install:\n%s", r.Combined())
	}
	r = e.Run(kcShimPath(e), "cver")
	if r.Code != 0 || !strings.Contains(r.Stdout, `"gitVersion": "v1.37.4"`) {
		t.Fatalf("kuberc alias via shim:\n%s", r.Combined())
	}
}

func kcLoadKubeconfig(t *testing.T, path string) (current string, nsOf func(string) string, has func(string) bool) {
	t.Helper()
	cfg, err := clientcmd.LoadFromFile(path)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	return cfg.CurrentContext,
		func(ctx string) string {
			if c, ok := cfg.Contexts[ctx]; ok {
				return c.Namespace
			}
			return "<missing>"
		},
		func(ctx string) bool { _, ok := cfg.Contexts[ctx]; return ok }
}

// kubectl config writes go to the dkctl kubeconfig, except edits of entries
// defined in a user file (spec 5.5.3 table).
func TestKubectlConfigWriteLocations(t *testing.T) {
	bin := dkctlBin(t)

	setup := func(t *testing.T, withDkctlKubeconfig bool) *testenv.Env {
		e := testenv.New(t)
		testenv.WriteFile(t, e.UserKubeconfig, testenv.RepoFile(t, "test/testdata/kubeconfig/user-sample.yaml"))
		if withDkctlKubeconfig {
			testenv.WriteFile(t, filepath.Join(e.DkctlHome, "kubeconfig"), testenv.RepoFile(t, "test/testdata/kubeconfig/dkctl-sample.yaml"))
		}
		return e
	}
	dkKubeconfig := func(e *testenv.Env) string { return filepath.Join(e.DkctlHome, "kubeconfig") }

	// Before any sync the dkctl kubeconfig is created empty, so use-context
	// lands in it (first existing file of the chain), not in the user file.
	t.Run("use-context to user context before sync", func(t *testing.T) {
		e := setup(t, false)
		e.AssertUntouched()
		for _, ctx := range []string{"user-ctx2", "user-ctx"} {
			r := e.Run(bin, "kubectl", "config", "use-context", ctx)
			if r.Code != 0 {
				t.Fatal(r.Combined())
			}
			cur, _, _ := kcLoadKubeconfig(t, dkKubeconfig(e))
			if cur != ctx {
				t.Fatalf("dkctl kubeconfig current-context %q want %q", cur, ctx)
			}
		}
	})

	t.Run("use-context between dkctl contexts", func(t *testing.T) {
		e := setup(t, true)
		e.AssertUntouched()
		if r := e.Run(bin, "kubectl", "config", "use-context", "demo-rw"); r.Code != 0 {
			t.Fatal(r.Combined())
		}
		cur, _, _ := kcLoadKubeconfig(t, dkKubeconfig(e))
		if cur != "demo-rw" {
			t.Fatalf("current-context %q", cur)
		}
		r := e.Run(bin, "kubectl", "config", "current-context")
		if strings.TrimSpace(r.Stdout) != "demo-rw" {
			t.Fatalf("merged current-context:\n%s", r.Combined())
		}
		// Both files' contexts are visible through the chain.
		r = e.Run(bin, "kubectl", "config", "get-contexts", "-o", "name")
		for _, c := range []string{"demo-ro", "demo-rw", "user-ctx"} {
			if !regexp.MustCompile(`(?m)^` + c + `$`).MatchString(r.Stdout) {
				t.Fatalf("context %s missing:\n%s", c, r.Combined())
			}
		}
	})

	t.Run("new entries go to the dkctl kubeconfig", func(t *testing.T) {
		e := setup(t, true)
		e.AssertUntouched()
		for _, args := range [][]string{
			{"kubectl", "config", "set-cluster", "new-cluster", "--server=https://127.0.0.1:7443"},
			{"kubectl", "config", "set-context", "new-ctx", "--cluster=new-cluster", "--namespace=ns1"},
		} {
			if r := e.Run(bin, args...); r.Code != 0 {
				t.Fatalf("%q:\n%s", args, r.Combined())
			}
		}
		_, ns, has := kcLoadKubeconfig(t, dkKubeconfig(e))
		if !has("new-ctx") || ns("new-ctx") != "ns1" {
			t.Fatalf("new-ctx not in dkctl kubeconfig")
		}
	})

	t.Run("namespace of a dkctl context is written to the dkctl kubeconfig", func(t *testing.T) {
		e := setup(t, true)
		e.AssertUntouched()
		if r := e.Run(bin, "kubectl", "config", "set-context", "--current", "--namespace=team-a"); r.Code != 0 {
			t.Fatal(r.Combined())
		}
		_, ns, _ := kcLoadKubeconfig(t, dkKubeconfig(e))
		if ns("demo-ro") != "team-a" {
			t.Fatalf("demo-ro namespace %q", ns("demo-ro"))
		}
	})

	// D10 exception: editing an entry defined in the user file writes the
	// user file (upstream ModifyConfig). Only that file is excluded.
	t.Run("editing a user-file context writes the user file", func(t *testing.T) {
		e := setup(t, true)
		e.AssertUntouched(e.UserKubeconfig)
		if r := e.Run(bin, "kubectl", "config", "use-context", "user-ctx"); r.Code != 0 {
			t.Fatal(r.Combined())
		}
		if r := e.Run(bin, "kubectl", "config", "set-context", "--current", "--namespace=x"); r.Code != 0 {
			t.Fatal(r.Combined())
		}
		cur, _, has := kcLoadKubeconfig(t, dkKubeconfig(e))
		if cur != "user-ctx" || has("user-ctx") {
			t.Fatalf("dkctl kubeconfig: current=%q has user-ctx=%v", cur, has("user-ctx"))
		}
		_, ns, _ := kcLoadKubeconfig(t, e.UserKubeconfig)
		if ns("user-ctx") != "x" {
			t.Fatalf("user file namespace %q", ns("user-ctx"))
		}
	})

	t.Run("--kubeconfig disables the chain", func(t *testing.T) {
		e := setup(t, false)
		e.AssertUntouched()
		other := filepath.Join(t.TempDir(), "kc")
		testenv.WriteFile(t, other, testenv.RepoFile(t, "test/testdata/kubeconfig/user-sample.yaml"))
		r := e.Run(bin, "kubectl", "--kubeconfig", other, "config", "get-contexts", "-o", "name")
		if r.Code != 0 || strings.TrimSpace(r.Stdout) != "user-ctx\nuser-ctx2" {
			t.Fatal(r.Combined())
		}
		if _, err := os.Stat(dkKubeconfig(e)); !os.IsNotExist(err) {
			t.Fatalf("dkctl kubeconfig created despite --kubeconfig: %v", err)
		}
	})

	t.Run("passthrough mode", func(t *testing.T) {
		e := setup(t, false)
		e.AssertUntouched()
		r := e.RunCmd(bin, []string{"kubectl", "config", "current-context"}, "DKCTL_KUBECONFIG_MODE=passthrough")
		if r.Code != 0 || strings.TrimSpace(r.Stdout) != "user-ctx" {
			t.Fatal(r.Combined())
		}
		if _, err := os.Stat(dkKubeconfig(e)); !os.IsNotExist(err) {
			t.Fatalf("dkctl kubeconfig created in passthrough mode: %v", err)
		}
	})

	// An unknown mode value is not passthrough: the chain is used and one
	// warning says the value was ignored.
	t.Run("unknown mode", func(t *testing.T) {
		e := setup(t, false)
		e.AssertUntouched()
		r := e.RunCmd(bin, []string{"kubectl", "config", "current-context"}, "DKCTL_KUBECONFIG_MODE=Passthrough")
		if r.Code != 0 || strings.Count(r.Stderr, `DKCTL_KUBECONFIG_MODE="Passthrough"`) != 1 {
			t.Fatal(r.Combined())
		}
		if _, err := os.Stat(dkKubeconfig(e)); err != nil {
			t.Fatalf("dkctl kubeconfig not created (chain not used): %v", err)
		}
	})
}

// fakeAPIServer serves just enough discovery for `kubectl api-resources`.
func kcFakeAPIServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}
	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		write(w, `{"major":"1","minor":"37","gitVersion":"v1.37.0","platform":"linux/amd64"}`)
	})
	mux.HandleFunc("/api", func(w http.ResponseWriter, _ *http.Request) {
		write(w, `{"kind":"APIVersions","versions":["v1"],"serverAddressByClientCIDRs":[{"clientCIDR":"0.0.0.0/0","serverAddress":"127.0.0.1"}]}`)
	})
	mux.HandleFunc("/apis", func(w http.ResponseWriter, _ *http.Request) {
		write(w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`)
	})
	mux.HandleFunc("/api/v1", func(w http.ResponseWriter, _ *http.Request) {
		write(w, `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"pods","singularName":"pod","namespaced":true,"kind":"Pod","verbs":["get","list"],"shortNames":["po"]}]}`)
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// The embedded kubectl keeps its discovery/HTTP cache under DKCTL_HOME
// (KUBECACHEDIR), never in ~/.kube/cache.
func TestKubectlCacheDirUnderDkctlHome(t *testing.T) {
	e := testenv.New(t)
	srv := kcFakeAPIServer(t)
	testenv.WriteFile(t, e.UserKubeconfig, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: fake
  cluster:
    server: %s
    insecure-skip-tls-verify: true
users:
- name: fake
  user:
    token: not-a-real-token
contexts:
- name: fake
  context: {cluster: fake, user: fake}
current-context: fake
`, srv.URL))
	e.AssertUntouched()
	bin := dkctlBin(t)
	r := e.Run(bin, "kubectl", "api-resources", "--request-timeout=10s")
	if r.Code != 0 || !strings.Contains(r.Stdout, "pods") {
		t.Fatalf("api-resources:\n%s", r.Combined())
	}
	cache := filepath.Join(e.DkctlHome, "cache", "kube")
	ents, err := os.ReadDir(cache)
	if err != nil || len(ents) == 0 {
		t.Fatalf("no kubectl cache under %s: %v %v", cache, ents, err)
	}
	if _, err := os.Stat(filepath.Join(e.Home, ".kube", "cache")); !os.IsNotExist(err) {
		t.Fatalf("~/.kube/cache created: %v", err)
	}
	// An explicit KUBECACHEDIR is respected.
	own := filepath.Join(t.TempDir(), "own-cache")
	r = e.RunCmd(bin, []string{"kubectl", "api-resources"}, "KUBECACHEDIR="+own)
	if r.Code != 0 {
		t.Fatal(r.Combined())
	}
	if ents, err := os.ReadDir(own); err != nil || len(ents) == 0 {
		t.Fatalf("KUBECACHEDIR not respected: %v %v", ents, err)
	}
}

// kcRunStderrPTY runs bin with stderr on a pseudo-terminal and stdout
// captured separately; Result.Stderr is the terminal output.
func kcRunStderrPTY(t *testing.T, e *testenv.Env, bin string, args []string, extra ...string) testenv.Result {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("pty tests need a Unix pseudo-terminal")
	}
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("pty unavailable: %v", err)
	}
	defer ptmx.Close()
	cmd := exec.Command(bin, args...)
	cmd.Env = e.Environ(extra...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, tty
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = tty.Close()
	var termOut bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(&termOut, ptmx)
	}()
	err = cmd.Wait()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("pty reader did not reach EOF after the process exited")
	}
	return testenv.Result{Stdout: out.String(), Stderr: termOut.String(), Code: code}
}

// The [rw] line follows the credentials kubectl actually uses: a kuberc
// alias that pins an rw context and a --user override count, not only a
// literal --context (spec 6.1.7).
func TestKubectlRWIndicatorEffectiveContext(t *testing.T) {
	e := testenv.New(t)
	testenv.WriteFile(t, filepath.Join(e.DkctlHome, "kubeconfig"), testenv.RepoFile(t, "test/testdata/kubeconfig/dkctl-sample.yaml"))
	testenv.WriteFile(t, e.Kuberc, `apiVersion: kubectl.config.k8s.io/v1beta1
kind: Preference
aliases:
  - name: rwver
    command: version
    options:
      - name: client
        default: "true"
      - name: context
        default: demo-rw
`)
	e.AssertUntouched()
	bin := dkctlBin(t)
	kcInstallHelloPlugin(t)

	cases := []struct {
		args []string
		want string // "" = no [rw] line
	}{
		{[]string{"kubectl", "version", "--client"}, ""},
		{[]string{"kubectl", "--context", "demo-rw", "version", "--client"}, "[rw] demo-rw"},
		{[]string{"kubectl", "rwver"}, "[rw] demo-rw"},
		{[]string{"kubectl", "--user", "dkctl-demo-rw", "version", "--client"}, "[rw] demo-ro (user dkctl-demo-rw)"},
		{[]string{"kubectl", "--context", "demo-rw", "--user", "dkctl-demo-ro", "version", "--client"}, ""},
		{[]string{"kubectl", "hello", "--context", "demo-rw"}, "[rw] demo-rw"},
	}
	for _, c := range cases {
		r := kcRunStderrPTY(t, e, bin, c.args)
		if r.Code != 0 {
			t.Fatalf("%q:\n%s", c.args, r.Combined())
		}
		has := strings.Contains(r.Stderr, "[rw]")
		if (c.want == "") == has || (c.want != "" && !strings.Contains(r.Stderr, c.want)) {
			t.Errorf("%q: want %q\n%s", c.args, c.want, r.Combined())
		}
		if strings.Contains(r.Stdout, "[rw]") {
			t.Errorf("%q: [rw] on stdout", c.args)
		}
	}
	// Not a terminal: never printed.
	if r := e.Run(bin, "kubectl", "rwver"); r.Code != 0 || strings.Contains(r.Stderr, "[rw]") {
		t.Fatalf("non-TTY:\n%s", r.Combined())
	}
}

// When the exec command of a dkctl user is gone (binary moved or
// upgraded), kubectl's error is followed by a 'dkctl config apply' hint;
// user contexts with a missing exec command get no dkctl hint.
func TestKubectlMissingExecCommandHint(t *testing.T) {
	e := testenv.New(t)
	gone := filepath.Join(t.TempDir(), "moved", testenv.ExeName("dkctl"))
	dk := strings.ReplaceAll(testenv.RepoFile(t, "test/testdata/kubeconfig/dkctl-sample.yaml"), "command: dkctl", "command: "+filepath.ToSlash(gone))
	dk = strings.ReplaceAll(dk, "https://demo.example.eks.amazonaws.com", "https://127.0.0.1:1")
	testenv.WriteFile(t, filepath.Join(e.DkctlHome, "kubeconfig"), dk)
	testenv.WriteFile(t, e.UserKubeconfig, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: u
  cluster: {server: "https://127.0.0.1:1", insecure-skip-tls-verify: true}
users:
- name: u
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: %s
      interactiveMode: Never
contexts:
- name: user-exec
  context: {cluster: u, user: u}
`, filepath.ToSlash(gone)))
	e.AssertUntouched()
	bin := dkctlBin(t)
	const hint = "'dkctl config apply'를 실행하세요"

	r := e.Run(bin, "kubectl", "get", "ns", "--request-timeout=5s")
	if r.Code == 0 || !strings.Contains(r.Stderr, "getting credentials") || !strings.Contains(r.Stderr, hint) {
		t.Fatalf("dkctl context:\n%s", r.Combined())
	}
	if strings.Count(r.Stderr, hint) != 1 {
		t.Fatalf("hint printed more than once:\n%s", r.Stderr)
	}
	r = e.Run(bin, "kubectl", "get", "ns", "--context", "user-exec", "--request-timeout=5s")
	if r.Code == 0 || !strings.Contains(r.Stderr, "getting credentials") || strings.Contains(r.Stderr, hint) {
		t.Fatalf("user context:\n%s", r.Combined())
	}
}

// With --kubeconfig or passthrough the embedded kubectl runs like upstream
// even when no home can be found (HOME unset in CI, cron, systemd); the
// KUBECONFIG chain still needs it.
func TestKubectlWithoutUserHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("HOME/USERPROFILE resolution is Unix-specific here")
	}
	e := testenv.New(t)
	testenv.WriteFile(t, e.UserKubeconfig, testenv.RepoFile(t, "test/testdata/kubeconfig/user-sample.yaml"))
	e.AssertUntouched()
	bin := dkctlBin(t)
	noHome := []string{"HOME=", "USERPROFILE=", "DKCTL_HOME="}

	r := e.RunCmd(bin, []string{"kubectl", "--kubeconfig", e.UserKubeconfig, "config", "current-context"}, noHome...)
	// The warning names upstream's cache location, which is relative
	// without a home (as with upstream kubectl).
	if r.Code != 0 || strings.TrimSpace(r.Stdout) != "user-ctx" || !strings.Contains(r.Stderr, "경고:") ||
		!strings.Contains(r.Stderr, "kubectl 캐시: "+filepath.Join(".kube", "cache")+" (현재 디렉터리 기준)") {
		t.Fatalf("--kubeconfig:\n%s", r.Combined())
	}
	r = e.RunCmd(bin, []string{"kubectl", "version", "--client"}, append(noHome, "DKCTL_KUBECONFIG_MODE=passthrough")...)
	if r.Code != 0 || !strings.Contains(r.Stdout, "v1.37.4") {
		t.Fatalf("passthrough:\n%s", r.Combined())
	}
	r = e.RunCmd(bin, []string{"kubectl", "version", "--client"}, noHome...)
	if r.Code != 1 || !strings.Contains(r.Stderr, "DKCTL_HOME") {
		t.Fatalf("chain mode must still fail:\n%s", r.Combined())
	}
}

// The home and cache directories kubectl uses are 0700 on every path,
// including --kubeconfig (client-go would create them 0750).
func TestKubectlCacheDirPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	e := testenv.New(t)
	srv := kcFakeAPIServer(t)
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	testenv.WriteFile(t, kc, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: fake
  cluster: {server: %q, insecure-skip-tls-verify: true}
users:
- name: fake
  user: {token: not-a-real-token}
contexts:
- name: fake
  context: {cluster: fake, user: fake}
current-context: fake
`, srv.URL))
	e.AssertUntouched()
	bin := dkctlBin(t)
	r := e.Run(bin, "kubectl", "--kubeconfig", kc, "api-resources", "--request-timeout=10s")
	if r.Code != 0 {
		t.Fatal(r.Combined())
	}
	for _, d := range []string{e.DkctlHome, filepath.Join(e.DkctlHome, "cache"), filepath.Join(e.DkctlHome, "cache", "kube")} {
		fi, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: mode %v want 0700", d, fi.Mode().Perm())
		}
	}
	// client-go chmods its cache files to 0660 and creates subdirectories
	// 0750; dkctl tightens the tree to 0600/0700 when kubectl finishes.
	if n := kcAssertPrivateTree(t, filepath.Join(e.DkctlHome, "cache", "kube")); n == 0 {
		t.Fatal("api-resources wrote no cache files")
	}

	// Loose entries left by an older build or an interrupted run are
	// tightened too, also when kubectl fails (fatal path).
	cache := filepath.Join(e.DkctlHome, "cache")
	old := filepath.Join(cache, "kube", "http", "old-entry")
	testenv.WriteFile(t, old, "x")
	for path, mode := range map[string]os.FileMode{old: 0o666, filepath.Join(cache, "kube", "http"): 0o750, filepath.Join(cache, "kube"): 0o755} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	r = e.Run(bin, "kubectl", "--kubeconfig", kc, "get", "no-such-resource", "--request-timeout=10s")
	if r.Code == 0 {
		t.Fatalf("expected a kubectl error:\n%s", r.Combined())
	}
	kcAssertPrivateTree(t, filepath.Join(e.DkctlHome, "cache", "kube"))
}

// A kubectl run that never returns to dkctl (Ctrl-C on -w, logs -f or
// port-forward; here SIGKILL) skips the tightening at the end. Its loose
// entries are tightened before the next kubectl run starts, even when that
// run is interrupted too.
func TestKubectlCacheTightenedBeforeRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	e := testenv.New(t)
	base := kcFakeAPIServer(t)
	hit := make(chan struct{}, 1)
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/hang", func(http.ResponseWriter, *http.Request) {
		select {
		case hit <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-time.After(30 * time.Second):
		}
	})
	mux.Handle("/", base.Config.Handler)
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	testenv.WriteFile(t, kc, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: fake
  cluster: {server: %q, insecure-skip-tls-verify: true}
users:
- name: fake
  user: {token: not-a-real-token}
contexts:
- name: fake
  context: {cluster: fake, user: fake}
current-context: fake
`, srv.URL))
	e.AssertUntouched()
	bin := dkctlBin(t)
	// A normal run fills the cache and records the stamp.
	if r := e.Run(bin, "kubectl", "--kubeconfig", kc, "api-resources", "--request-timeout=10s"); r.Code != 0 {
		t.Fatal(r.Combined())
	}
	cacheKube := filepath.Join(e.DkctlHome, "cache", "kube")
	kcAssertPrivateTree(t, cacheKube)

	// What an interrupted run leaves behind: client-go's 0750 directories
	// and 0660 files, deep in the tree and in existing directories.
	var disc string
	_ = filepath.WalkDir(filepath.Join(cacheKube, "discovery"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			disc = path
		}
		return nil
	})
	if disc == "" {
		t.Fatal("no discovery cache directory")
	}
	leftovers := []string{
		filepath.Join(cacheKube, "http", "interrupted"),
		filepath.Join(disc, "serverresources.json.interrupted"),
		filepath.Join(cacheKube, "discovery", "other_443", "v1", "serverresources.json"),
	}
	for _, f := range leftovers {
		testenv.WriteFile(t, f, "x")
		for p := filepath.Dir(f); p != cacheKube; p = filepath.Dir(p) {
			if err := os.Chmod(p, 0o750); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(f, 0o660); err != nil {
			t.Fatal(err)
		}
	}

	// The next run is killed while kubectl waits for the server, so only
	// the tightening before kubectl runs can have fixed the leftovers.
	cmd := exec.Command(bin, "kubectl", "--kubeconfig", kc, "get", "--raw", "/hang")
	cmd.Env = e.Environ()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hit:
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("kubectl did not reach the server:\n%s", out.String())
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	kcAssertPrivateTree(t, cacheKube)
}

// kcAssertPrivateTree checks that every directory under root is 0700 and
// every regular file 0600, and returns the number of files.
func kcAssertPrivateTree(t *testing.T, root string) int {
	t.Helper()
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if fi.Mode().Perm() != 0o700 {
				t.Errorf("%s: mode %v want 0700", path, fi.Mode().Perm())
			}
		case fi.Mode().IsRegular():
			files++
			if fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: mode %v want 0600", path, fi.Mode().Perm())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// Completion after dkctl global flags is delegated to kubectl, and --home
// is applied (spec 5.1).
func TestKubectlCompletionAfterGlobalFlags(t *testing.T) {
	e := testenv.New(t)
	e.AssertUntouched()
	bin := dkctlBin(t)
	other := filepath.Join(t.TempDir(), "other home")
	for _, args := range [][]string{
		{"__complete", "--home", other, "kubectl", "con"},
		{"__completeNoDesc", "--home=" + other, "--log-level", "debug", "kubectl", "con"},
		{"__complete", "--log-level=error", "kubectl", "con"},
	} {
		r := e.Run(bin, args...)
		if r.Code != 0 || !regexp.MustCompile(`(?m)^config(\t|$)`).MatchString(r.Stdout) {
			t.Fatalf("%q:\n%s", args, r.Combined())
		}
	}
	if _, err := os.Stat(filepath.Join(other, "kubeconfig")); err != nil {
		t.Fatalf("--home not applied: %v", err)
	}
}

// A dkctl home that is not a directory is reported once with a hint, and
// "~" in --home= is the user home, not a directory named "~" in the cwd.
func TestKubectlHomeValidation(t *testing.T) {
	e := testenv.New(t)
	e.AssertUntouched()
	bin := dkctlBin(t)
	file := filepath.Join(t.TempDir(), "file")
	testenv.WriteFile(t, file, "")
	r := e.RunCmd(bin, []string{"kubectl", "version", "--client"}, "DKCTL_HOME="+file)
	if r.Code != 1 || !strings.Contains(r.Stderr, "디렉터리가 아닙니다") || !strings.Contains(r.Stderr, "--home") {
		t.Fatalf("file home:\n%s", r.Combined())
	}

	cwd := t.TempDir()
	r = testenv.RunIn(t, cwd, e.Environ(), bin, "--home=~/dk-tilde", "kubectl", "version", "--client")
	if r.Code != 0 {
		t.Fatal(r.Combined())
	}
	if _, err := os.Stat(filepath.Join(e.Home, "dk-tilde", "kubeconfig")); err != nil {
		t.Fatalf("~ not expanded to the user home: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(cwd, "~")); !os.IsNotExist(err) {
		t.Fatalf("literal ~ directory created: %v", err)
	}
}
