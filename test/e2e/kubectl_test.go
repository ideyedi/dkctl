// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ideyedi/dkctl/test/testenv"
)

func TestKubectlE2EGetNodes(t *testing.T) {
	e := newClusterEnv(t)
	bin := dkctlBin(t)
	r := e.Run(bin, "kubectl", "get", "nodes", "-o", "wide")
	if r.Code != 0 || !strings.Contains(r.Stdout, "Ready") {
		t.Fatalf("get nodes:\n%s", r.Combined())
	}
	r = e.Run(bin, "kubectl", "version", "-o", "json")
	if r.Code != 0 || !strings.Contains(r.Stdout, `"serverVersion"`) || !strings.Contains(r.Stdout, `"gitVersion": "v1.37.4"`) {
		t.Fatalf("version:\n%s", r.Combined())
	}
	// Discovery/HTTP cache lives under DKCTL_HOME, never ~/.kube/cache
	// (AssertUntouched covers ~/.kube).
	if ents, err := os.ReadDir(filepath.Join(e.DkctlHome, "cache", "kube")); err != nil || len(ents) == 0 {
		t.Fatalf("no kubectl cache under DKCTL_HOME: %v", err)
	}
}

func TestKubectlE2ECompletionResources(t *testing.T) {
	e := newClusterEnv(t)
	bin := dkctlBin(t)
	r := e.Run(bin, "__complete", "kubectl", "get", "po")
	if r.Code != 0 {
		t.Fatalf("__complete:\n%s", r.Combined())
	}
	if !regexp.MustCompile(`(?m)^pods(\t|$)`).MatchString(r.Stdout) {
		t.Fatalf("no pods candidate:\n%s", r.Stdout)
	}
	if !regexp.MustCompile(`(?m)^:[0-9]+$`).MatchString(r.Stdout) {
		t.Fatalf("no directive line:\n%s", r.Stdout)
	}
	// dkctl global flags before "kubectl" (spec 5.1) do not stop the
	// delegation; --home is applied (the cluster is in ~/.kube/config).
	r = e.Run(bin, "__complete", "--home", filepath.Join(t.TempDir(), "other"), "--log-level", "debug", "kubectl", "get", "po")
	if r.Code != 0 || !regexp.MustCompile(`(?m)^pods(\t|$)`).MatchString(r.Stdout) {
		t.Fatalf("__complete after global flags:\n%s", r.Combined())
	}
}

func TestKubectlE2EApplyDelete(t *testing.T) {
	e := newClusterEnv(t)
	bin := dkctlBin(t)
	ns := fmt.Sprintf("dkctl-e2e-%d", time.Now().UnixNano()%1_000_000)
	manifest := filepath.Join(t.TempDir(), "m.yaml")
	testenv.WriteFile(t, manifest, fmt.Sprintf(`apiVersion: v1
kind: Namespace
metadata:
  name: %[1]s
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: dkctl-e2e
  namespace: %[1]s
data:
  hello: world
`, ns))
	t.Cleanup(func() {
		_ = e.Run(bin, "kubectl", "delete", "namespace", ns, "--ignore-not-found", "--wait=false")
	})

	r := e.Run(bin, "kubectl", "apply", "-f", manifest)
	if r.Code != 0 || !strings.Contains(r.Stdout, "configmap/dkctl-e2e") {
		t.Fatalf("apply:\n%s", r.Combined())
	}

	// Through the argv[0] shim as well.
	if r := e.Run(bin, "shim", "install"); r.Code != 0 {
		t.Fatalf("shim install:\n%s", r.Combined())
	}
	shim := filepath.Join(e.DkctlHome, "bin", testenv.ExeName("kubectl"))
	r = e.Run(shim, "get", "configmap", "dkctl-e2e", "-n", ns, "-o", "jsonpath={.data.hello}")
	if r.Code != 0 || r.Stdout != "world" {
		t.Fatalf("get via shim:\n%s", r.Combined())
	}

	r = e.Run(bin, "kubectl", "delete", "-f", manifest, "--wait=true", "--timeout=120s")
	if r.Code != 0 {
		t.Fatalf("delete:\n%s", r.Combined())
	}
	r = e.Run(bin, "kubectl", "get", "configmap", "dkctl-e2e", "-n", ns)
	if r.Code == 0 {
		t.Fatalf("configmap still exists:\n%s", r.Combined())
	}
	if runtime.GOOS == "linux" && !strings.Contains(r.Stderr, "NotFound") && !strings.Contains(r.Stderr, "not found") {
		t.Logf("unexpected error text:\n%s", r.Combined())
	}
}
