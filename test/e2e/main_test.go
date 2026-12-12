// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build e2e

// Package e2e runs dkctl against a kind cluster (Linux CI; locally with
// Docker). The cluster is created once per package with its own
// kubeconfig file, so the developer's ~/.kube/config is never touched.
//
// Environment:
//
//	DKCTL_E2E_KUBECONFIG  use this existing cluster kubeconfig instead of
//	                      creating a kind cluster (never modified)
//	DKCTL_E2E_KEEP=1      keep the kind cluster after the run
package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ideyedi/dkctl/test/testenv"
)

const (
	kindNodeImage = "kindest/node:v1.37.0"
)

var (
	// clusterKubeconfig is the kubeconfig of the e2e cluster ("" = skip).
	clusterKubeconfig string
	skipReason        string
)

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	cleanup, err := setupCluster()
	if err != nil {
		skipReason = err.Error()
		fmt.Fprintf(os.Stderr, "e2e: cluster unavailable, tests will be skipped: %v\n", err)
	}
	code := m.Run()
	if cleanup != nil {
		cleanup()
	}
	testenv.CleanupBuilds()
	return code
}

func setupCluster() (func(), error) {
	if kc := os.Getenv("DKCTL_E2E_KUBECONFIG"); kc != "" {
		// Work on a copy so nothing can write the provided file.
		b, err := os.ReadFile(kc)
		if err != nil {
			return nil, err
		}
		dir, err := os.MkdirTemp("", "dkctl-e2e-")
		if err != nil {
			return nil, err
		}
		clusterKubeconfig = filepath.Join(dir, "kubeconfig")
		if err := os.WriteFile(clusterKubeconfig, b, 0o600); err != nil {
			return nil, err
		}
		return func() { _ = os.RemoveAll(dir) }, nil
	}
	kind, err := testenv.LookTool("kind")
	if err != nil {
		return nil, err
	}
	if _, err := exec.LookPath("docker"); err != nil {
		return nil, fmt.Errorf("docker: %w", testenv.ErrSkip)
	}
	if out, err := exec.Command("docker", "info").CombinedOutput(); err != nil {
		return nil, fmt.Errorf("docker info: %w: %s", err, out)
	}
	dir, err := os.MkdirTemp("", "dkctl-e2e-")
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("dkctl-e2e-%d", os.Getpid())
	kc := filepath.Join(dir, "kubeconfig")
	start := time.Now()
	cmd := exec.Command(kind, "create", "cluster", "--name", name, "--image", kindNodeImage, "--kubeconfig", kc, "--wait", "120s")
	cmd.Env = testenv.ToolEnv()
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		_ = exec.Command(kind, "delete", "cluster", "--name", name, "--kubeconfig", kc).Run()
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("kind create cluster: %w", err)
	}
	fmt.Fprintf(os.Stderr, "e2e: kind cluster %s ready in %s\n", name, time.Since(start).Round(time.Second))
	clusterKubeconfig = kc
	return func() {
		if os.Getenv("DKCTL_E2E_KEEP") == "1" {
			fmt.Fprintf(os.Stderr, "e2e: keeping kind cluster %s (kubeconfig %s)\n", name, kc)
			return
		}
		del := exec.Command(kind, "delete", "cluster", "--name", name, "--kubeconfig", kc)
		del.Env = testenv.ToolEnv()
		del.Stdout, del.Stderr = os.Stderr, os.Stderr
		_ = del.Run()
		_ = os.RemoveAll(dir)
	}, nil
}

// requireCluster skips t when no cluster is available.
func requireCluster(t *testing.T) {
	t.Helper()
	if clusterKubeconfig == "" {
		t.Skipf("no e2e cluster: %s", skipReason)
	}
}

// newClusterEnv returns an isolated env whose user ~/.kube/config is a
// copy of the cluster kubeconfig, with AssertUntouched applied.
func newClusterEnv(t *testing.T) *testenv.Env {
	t.Helper()
	requireCluster(t)
	e := testenv.New(t)
	b, err := os.ReadFile(clusterKubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	testenv.WriteFile(t, e.UserKubeconfig, string(b))
	e.AssertUntouched()
	return e
}
