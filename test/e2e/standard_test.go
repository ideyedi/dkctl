// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build e2e

package e2e

import (
	"encoding/base64"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"

	"github.com/ideyedi/dkctl/test/testenv"
)

// TestStandardE2EKindCatalog syncs a variant of the standard-repo fixture
// whose only cluster points at the kind API server (allowed through
// DKCTL_EXTRA_ENDPOINT_HOSTS), switches to it and checks where the k9s
// configuration lands (M4). kind does not validate EKS tokens, so only the
// context switch and the file layout are verified.
func TestStandardE2EKindCatalog(t *testing.T) {
	e := newClusterEnv(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not found")
	}
	// The fixture commit is unsigned: turn verification off explicitly
	// instead of relying on an empty embedded allowed_signers.
	e.DisableSignatureVerification()
	bin := dkctlBin(t)

	kcfg, err := clientcmd.LoadFromFile(clusterKubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	kctx := kcfg.Contexts[kcfg.CurrentContext]
	kcl := kcfg.Clusters[kctx.Cluster]
	if !strings.HasPrefix(kcl.Server, "https://127.0.0.1:") {
		t.Skipf("unexpected kind server %q", kcl.Server)
	}

	repo := filepath.Join(e.Root, "standard-repo")
	src := filepath.Join(testenv.ModuleRoot(t), "test", "testdata", "standard-repo")
	if err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		// Per-cluster k9s files of the fixture clusters are not needed.
		if strings.HasPrefix(filepath.ToSlash(rel), "k9s/clusters") {
			return nil
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(repo, rel), 0o700)
		}
		testenv.CopyFile(t, path, filepath.Join(repo, rel))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	testenv.WriteFile(t, filepath.Join(repo, "clusters.yaml"), fmt.Sprintf(`apiVersion: dkctl/v1
kind: ClusterCatalog
clusters:
  - name: kind-test
    eksName: kind-test
    region: us-east-1
    accountId: "123456789012"
    endpoint: %s
    certificateAuthorityData: %s
    access:
      ro:
        awsProfile: kind-ro
      rw:
        awsProfile: kind-rw
`, kcl.Server, base64.StdEncoding.EncodeToString(kcl.CertificateAuthorityData)))
	for _, args := range [][]string{
		{"init", "-q", "-b", "stable"},
		{"add", "-A"},
		{"-c", "user.name=dkctl-test", "-c", "user.email=dkctl-test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "kind fixture"},
	} {
		c := exec.Command(git, args...)
		c.Dir = repo
		c.Env = e.GitEnv()
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	extra := "DKCTL_EXTRA_ENDPOINT_HOSTS=127.0.0.1"
	run := func(args ...string) testenv.Result {
		t.Helper()
		r := e.RunCmd(bin, args, extra)
		if r.Code != 0 {
			t.Fatalf("dkctl %v: exit %d\n%s", args, r.Code, r.Combined())
		}
		return r
	}

	r := run("config", "sync", "--repo", repo)
	if !strings.Contains(r.Stdout, "표준 설정 동기화 완료: stable @ ") || !strings.Contains(r.Stdout, "(클러스터 1개)") {
		t.Fatalf("unexpected sync output:\n%s", r.Combined())
	}
	if !strings.Contains(r.Stderr, "DKCTL_EXTRA_ENDPOINT_HOSTS") {
		t.Fatalf("sync did not warn about DKCTL_EXTRA_ENDPOINT_HOSTS:\n%s", r.Stderr)
	}

	r = run("use", "kind-test")
	if !strings.Contains(r.Stdout, "현재 컨텍스트: kind-test-ro (읽기전용, AWS 프로필 kind-ro)") {
		t.Fatalf("unexpected use output:\n%s", r.Combined())
	}
	r = run("kubectl", "config", "current-context")
	if strings.TrimSpace(r.Stdout) != "kind-test-ro" {
		t.Fatalf("kubectl current-context = %q", r.Stdout)
	}
	r = run("kubectl", "config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}")
	if strings.TrimSpace(r.Stdout) != kcl.Server {
		t.Fatalf("server = %q, want %q", r.Stdout, kcl.Server)
	}

	r = run("tui", "info")
	k9sDir := filepath.Join(e.DkctlHome, "k9s")
	for _, want := range []string{filepath.Join(k9sDir, "config.yaml"), filepath.Join(e.DkctlHome, "logs", "k9s")} {
		if !strings.Contains(r.Stdout, want) {
			t.Fatalf("tui info does not show %s:\n%s", want, r.Stdout)
		}
	}
	// apply rendered the standard k9s files and the per-context dirs.
	for _, rel := range []string{"config.yaml", "plugins.yaml", ".dkctl-managed.json",
		filepath.Join("clusters", "dkctl-kind-test", "kind-test-rw", "config.yaml")} {
		if _, err := os.Stat(filepath.Join(k9sDir, rel)); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}
}
