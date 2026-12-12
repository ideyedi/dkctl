// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
)

// testDoctorEnv is a doctorEnv that runs no external program and isolates
// the AWS files.
func testDoctorEnv(t *testing.T, p home.Paths, goos string, env map[string]string) doctorEnv {
	t.Helper()
	aws := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(aws, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(aws, "credentials"))
	return doctorEnv{
		p:        p,
		goos:     goos,
		getenv:   func(k string) string { return env[k] },
		lookPath: func(string) (string, error) { return "", errors.New("not found") },
		exe:      func() (string, error) { return "", errors.New("no exe") },
		now:      time.Now(),
	}
}

// isolateHomes points every home at fresh temp dirs and returns the dkctl
// home.
func isolateHomes(t *testing.T) string {
	t.Helper()
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("USERPROFILE", uh)
	t.Setenv("KUBECONFIG", "")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(uh, "aws-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(uh, "aws-credentials"))
	h := filepath.Join(uh, "dkctl-home")
	t.Setenv("DKCTL_HOME", h)
	return h
}

// Recovery notices of an interrupted sync reach stderr under doctor
// (6.2.6), and the stdout report stays free of them.
func TestDoctorReportsRecoveryOnStderr(t *testing.T) {
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	old := filepath.Join(p.StandardDir(), ".old-100")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	out, errOut, _ := run(t, "doctor")
	if !strings.Contains(errOut, "중단된 sync를 복구했습니다") {
		t.Fatalf("recovery notice missing from stderr:\n%s", errOut)
	}
	if strings.Contains(out, "중단된 sync를 복구했습니다") {
		t.Fatalf("recovery notice on stdout:\n%s", out)
	}
	if _, err := os.Stat(p.StandardCurrent()); err != nil {
		t.Fatalf("recovery did not run: %v", err)
	}
}

// `dkctl config path` warns about a stale kubeconfig exec path (6.1.3).
func TestConfigPathWarnsCommandPathMismatch(t *testing.T) {
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	data, err := os.ReadFile(filepath.Join("..", "..", "test", "testdata", "kubeconfig", "dkctl-sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Kubeconfig(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "dkctl-new")
	orig := kubeconfig.ExecutableFunc
	kubeconfig.ExecutableFunc = func() (string, error) { return exe, nil }
	t.Cleanup(func() { kubeconfig.ExecutableFunc = orig })

	out, errOut, code := run(t, "config", "path")
	if code != 0 || !strings.Contains(out, h) {
		t.Fatalf("code=%d out=%s", code, out)
	}
	if !strings.Contains(errOut, kubeconfig.CommandPathWarning("dkctl", exe)) {
		t.Fatalf("command-path warning missing:\n%s", errOut)
	}
}

// Check 11 prints the dkctl home actually in use and the AWS SDK files.
func TestDoctorHomeCheckPrintsResolvedPaths(t *testing.T) {
	isolateHomes(t)
	p := home.Paths{Root: filepath.Join(t.TempDir(), "custom-dkctl")}
	e := testDoctorEnv(t, p, "windows", map[string]string{"HOME": `/c/msys/home/u`, "USERPROFILE": `C:\Users\u`})
	awsCfg := filepath.Join(t.TempDir(), "aws-config")
	awsCreds := filepath.Join(t.TempDir(), "aws-credentials")
	t.Setenv("AWS_CONFIG_FILE", awsCfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", awsCreds)
	var msg string
	for _, r := range runDoctor(&cobra.Command{}, e) {
		if r.Name == "홈 디렉터리" {
			msg = r.Msg
		}
	}
	if msg == "" {
		t.Fatal("home check missing")
	}
	for _, want := range []string{"dkctl 홈 " + p.Root, "kubeconfig 기본 " + filepath.Join(home.UserHome(), ".kube", "config"), "AWS config " + awsCfg, "AWS credentials " + awsCreds} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message %q lacks %q", msg, want)
		}
	}
}
