// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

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
	bin := testenv.BuildDkctl(t)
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
	bin := testenv.BuildDkctl(t)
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
	testenv.CopyFile(t, testenv.BuildDkctl(t), src)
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
	bin := testenv.BuildDkctl(t)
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
	bin := testenv.BuildDkctl(t)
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
	bin := testenv.BuildDkctl(t)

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
	bin := testenv.BuildDkctl(t)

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
	bin := testenv.BuildDkctl(t)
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
