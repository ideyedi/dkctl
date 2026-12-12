// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package testenv

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

var (
	buildMu    sync.Mutex
	buildCache = map[string]string{}
	buildDir   string
)

// ModuleRoot returns the dkctl repository root (the directory holding the
// go.mod of github.com/ideyedi/dkctl).
func ModuleRoot(t testing.TB) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.Contains(string(b), "module github.com/ideyedi/dkctl\n") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("dkctl module root not found")
		}
		dir = parent
	}
}

// versionsEnv reads hack/versions.env.
func versionsEnv(root string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(filepath.Join(root, "hack", "versions.env"))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[k] = v
		}
	}
	return out
}

// LDFlags returns the same version ldflags as the Makefile build target.
func LDFlags(root string) string {
	v := versionsEnv(root)
	kv := v["KUBECTL_VERSION"]
	if kv == "" {
		kv = "v1.37.4"
	}
	minor := "37"
	if parts := strings.Split(strings.TrimPrefix(kv, "v"), "."); len(parts) >= 2 {
		minor = parts[1]
	}
	k9s := v["K9S_FORK_VERSION"]
	if k9s == "" {
		k9s = "unknown"
	}
	const pkg = "github.com/ideyedi/dkctl/internal/buildinfo"
	flags := []string{
		"-X " + pkg + ".KubectlVersion=" + kv,
		"-X " + pkg + ".K9sVersion=" + k9s,
		"-X github.com/derailed/k9s/cmd.version=" + k9s,
	}
	for _, p := range []string{"k8s.io/component-base/version", "k8s.io/client-go/pkg/version"} {
		flags = append(flags,
			"-X "+p+".gitVersion="+kv,
			"-X "+p+".gitMajor=1",
			"-X "+p+".gitMinor="+minor,
			"-X "+p+".gitTreeState=clean",
		)
	}
	return strings.Join(flags, " ")
}

// BuildDkctl builds ./cmd/dkctl once per test binary and tag set and
// returns the path of the executable. Builds use the environment captured
// before tests changed HOME, so the Go build cache is reused.
func BuildDkctl(t testing.TB, tags ...string) string {
	t.Helper()
	sort.Strings(tags)
	key := strings.Join(tags, ",")
	buildMu.Lock()
	defer buildMu.Unlock()
	if p, ok := buildCache[key]; ok {
		return p
	}
	root := ModuleRoot(t)
	if buildDir == "" {
		d, err := os.MkdirTemp("", "dkctl-testbin-")
		if err != nil {
			t.Fatal(err)
		}
		buildDir = d
	}
	name := "dkctl"
	if key != "" {
		name += "-" + strings.ReplaceAll(key, ",", "-")
	}
	out := filepath.Join(buildDir, name, ExeName("dkctl"))
	args := []string{"build", "-trimpath", "-ldflags", LDFlags(root), "-o", out}
	if key != "" {
		args = append(args, "-tags", key)
	}
	args = append(args, "./cmd/dkctl")
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Env = ToolEnv("CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build dkctl (tags %q): %v\n%s", key, err, b)
	}
	buildCache[key] = out
	return out
}

// BuildGoProgram compiles a single-file Go program (source) into dir/name
// (with .exe on Windows) and returns its path. The program may only use the
// standard library.
func BuildGoProgram(t testing.TB, dir, name, source string) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "main.go"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "go.mod"), []byte("module helperprog\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, ExeName(name))
	cmd := exec.Command("go", "build", "-o", out, ".")
	cmd.Dir = src
	cmd.Env = ToolEnv("CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", name, err, b)
	}
	return out
}

// CleanupBuilds removes binaries built by BuildDkctl. Call it from
// TestMain after m.Run().
func CleanupBuilds() {
	buildMu.Lock()
	defer buildMu.Unlock()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
		buildDir = ""
		buildCache = map[string]string{}
	}
}

// Main is a TestMain helper: it runs the tests and removes built binaries.
func Main(m interface{ Run() int }) int {
	code := m.Run()
	CleanupBuilds()
	return code
}

// ErrSkip is returned by helpers that decide a prerequisite is missing.
var ErrSkip = errors.New("prerequisite missing")

// LookTool finds name on PATH or in $GOPATH/bin (~/go/bin).
func LookTool(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, e := range origEnv {
		if strings.HasPrefix(e, "HOME=") || strings.HasPrefix(e, "USERPROFILE=") {
			p := filepath.Join(strings.SplitN(e, "=", 2)[1], "go", "bin", ExeName(name))
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("%s: %w", name, ErrSkip)
}
