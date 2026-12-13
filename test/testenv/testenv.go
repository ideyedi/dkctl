// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package testenv isolates integration and e2e tests from the developer's
// real environment (spec 9.2) and checks that user files are never written
// (spec 9.4). It also builds the dkctl binary for tests that execute it.
package testenv

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// origEnv is the environment captured before any test changes it. It is
// used to run the Go toolchain (GOCACHE/GOMODCACHE depend on HOME).
var origEnv = os.Environ()

// Env is an isolated test environment. All paths live under t.TempDir().
type Env struct {
	t *testing.T

	// Root is the temporary directory holding everything below.
	Root string
	// Home is the fake user home (HOME and USERPROFILE).
	Home string
	// DkctlHome is DKCTL_HOME.
	DkctlHome string
	// UserKubeconfig is <Home>/.kube/config (not created by New).
	UserKubeconfig string
	// Kuberc is <Home>/.kube/kuberc (not created by New).
	Kuberc string
	// AWSConfig and AWSCredentials are AWS_CONFIG_FILE and
	// AWS_SHARED_CREDENTIALS_FILE (not created by New).
	AWSConfig      string
	AWSCredentials string
	// LocalAppData and AppData are the Windows profile directories.
	LocalAppData string
	AppData      string
	// GitConfig is an empty file used as GIT_CONFIG_GLOBAL and
	// GIT_CONFIG_SYSTEM, so no developer or system git config applies.
	GitConfig string
}

// New sets up an isolated environment for t: DKCTL_HOME, HOME, USERPROFILE,
// XDG_*, KUBECONFIG, AWS_CONFIG_FILE, AWS_SHARED_CREDENTIALS_FILE, and
// related variables point at temporary paths or are cleared. AWS endpoint
// overrides, DKCTL_TEST_ALLOWED_SIGNERS and inherited GIT_* variables are
// removed, and git reads no global or system config. Tests using it must
// not run in parallel (t.Setenv).
func New(t *testing.T) *Env {
	t.Helper()
	root := t.TempDir()
	// Resolve symlinks (macOS /var -> /private/var) so path comparisons
	// with what the binary reports are exact.
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	e := &Env{
		t:         t,
		Root:      root,
		Home:      filepath.Join(root, "home"),
		DkctlHome: filepath.Join(root, "dkctl-home"),
	}
	e.UserKubeconfig = filepath.Join(e.Home, ".kube", "config")
	e.Kuberc = filepath.Join(e.Home, ".kube", "kuberc")
	e.AWSConfig = filepath.Join(e.Home, ".aws", "config")
	e.AWSCredentials = filepath.Join(e.Home, ".aws", "credentials")
	e.LocalAppData = filepath.Join(e.Home, "AppData", "Local")
	e.AppData = filepath.Join(e.Home, "AppData", "Roaming")
	if err := os.MkdirAll(e.Home, 0o700); err != nil {
		t.Fatal(err)
	}

	set := map[string]string{
		"HOME":                        e.Home,
		"USERPROFILE":                 e.Home,
		"HOMEDRIVE":                   "",
		"HOMEPATH":                    "",
		"LOCALAPPDATA":                e.LocalAppData,
		"APPDATA":                     e.AppData,
		"DKCTL_HOME":                  e.DkctlHome,
		"DKCTL_KUBECONFIG_MODE":       "",
		"DKCTL_NONINTERACTIVE":        "",
		"DKCTL_EXTRA_ENDPOINT_HOSTS":  "",
		"KUBECONFIG":                  "",
		"KUBECACHEDIR":                "",
		"KUBERC":                      "",
		"KUBECTL_KUBERC":              "",
		"K9S_CONFIG_DIR":              "",
		"K9S_LOGS_DIR":                "",
		"K9S_SKIN":                    "",
		"XDG_CONFIG_HOME":             "",
		"XDG_DATA_HOME":               "",
		"XDG_STATE_HOME":              "",
		"XDG_CACHE_HOME":              "",
		"XDG_CONFIG_DIRS":             "",
		"XDG_DATA_DIRS":               "",
		"AWS_CONFIG_FILE":             e.AWSConfig,
		"AWS_SHARED_CREDENTIALS_FILE": e.AWSCredentials,
		"AWS_EC2_METADATA_DISABLED":   "true",
		"AWS_PROFILE":                 "",
		"AWS_DEFAULT_PROFILE":         "",
		"AWS_ACCESS_KEY_ID":           "",
		"AWS_SECRET_ACCESS_KEY":       "",
		"AWS_SESSION_TOKEN":           "",
		"AWS_ENDPOINT_URL_STS":        "",
		"AWS_REGION":                  "",
		"AWS_DEFAULT_REGION":          "",
	}
	for k, v := range set {
		t.Setenv(k, v)
	}
	// Variables that change endpoints or dkctltest behaviour are removed
	// (not just emptied) so neither the SDK nor git sees them at all.
	for _, k := range unsetVars {
		unsetenv(t, k)
	}
	// git variables exported by hooks (GIT_DIR, GIT_INDEX_FILE, ...) or by
	// the developer's shell would redirect test and dkctl git commands to
	// another repository or config.
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && isGitVar(k) {
			unsetenv(t, k)
		}
	}
	e.GitConfig = filepath.Join(root, "gitconfig-empty")
	if err := os.WriteFile(e.GitConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   e.GitConfig,
		"GIT_CONFIG_SYSTEM":   e.GitConfig,
		"GIT_TERMINAL_PROMPT": "0",
	} {
		t.Setenv(k, v)
	}
	return e
}

// unsetVars are removed from the environment by New (spec 9.2): AWS
// endpoint selection, which would move presigned token hosts or STS calls
// away from the fixtures, the dkctltest allowed_signers override, and the
// dkctl variables that change what `dkctl eks token` writes to stderr (a
// developer's DKCTL_LOG_LEVEL, a DKCTL_EXEC_LOG left over from dkctl tui).
var unsetVars = []string{
	"AWS_ENDPOINT_URL",
	"AWS_ENDPOINT_URL_EKS",
	"AWS_USE_FIPS_ENDPOINT",
	"AWS_USE_DUALSTACK_ENDPOINT",
	"AWS_STS_REGIONAL_ENDPOINTS",
	"AWS_IGNORE_CONFIGURED_ENDPOINT_URLS",
	"AWS_CA_BUNDLE",
	"AWS_ROLE_ARN",
	"AWS_ROLE_SESSION_NAME",
	"AWS_WEB_IDENTITY_TOKEN_FILE",
	"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
	"AWS_CONTAINER_CREDENTIALS_FULL_URI",
	"AWS_CONTAINER_AUTHORIZATION_TOKEN",
	"AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE",
	"DKCTL_TEST_ALLOWED_SIGNERS",
	"DKCTL_LOG_LEVEL",
	"DKCTL_EXEC_LOG",
}

// isGitVar reports whether name is a git environment variable that tests
// must not inherit. GIT_EXEC_PATH only locates git's own helpers.
func isGitVar(name string) bool {
	if runtime.GOOS == "windows" {
		name = strings.ToUpper(name)
	}
	return strings.HasPrefix(name, "GIT_") && name != "GIT_EXEC_PATH"
}

// withoutGitVars returns env without the variables isGitVar matches.
func withoutGitVars(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok && isGitVar(k) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// unsetenv removes k for the rest of the test; t.Setenv restores the
// previous value afterwards.
func unsetenv(t *testing.T, k string) {
	t.Helper()
	t.Setenv(k, "")
	if err := os.Unsetenv(k); err != nil {
		t.Fatal(err)
	}
}

// GitEnv returns the environment for git commands run by the test itself
// (fixture repositories): the isolated environment without inherited git
// variables, an empty global and system git config, a fixed identity and
// no prompts, plus extra entries.
func (e *Env) GitEnv(extra ...string) []string {
	env := withoutGitVars(os.Environ())
	env = append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+e.GitConfig,
		"GIT_CONFIG_SYSTEM="+e.GitConfig,
		"GIT_AUTHOR_NAME=dkctl-test", "GIT_AUTHOR_EMAIL=dkctl-test@example.invalid",
		"GIT_COMMITTER_NAME=dkctl-test", "GIT_COMMITTER_EMAIL=dkctl-test@example.invalid",
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
	)
	return append(env, extra...)
}

// DisableSignatureVerification points DKCTL_TEST_ALLOWED_SIGNERS at an
// empty file: binaries and in-process code built with the dkctltest tag
// then sync unsigned fixture commits with a warning, whatever the embedded
// trust/allowed_signers holds (6.2.2 step 5).
func (e *Env) DisableSignatureVerification() {
	e.t.Helper()
	p := filepath.Join(e.Root, "allowed_signers-empty")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		e.t.Fatal(err)
	}
	e.t.Setenv("DKCTL_TEST_ALLOWED_SIGNERS", p)
}

// Environ returns the current process environment plus extra KEY=VALUE
// entries (later entries win).
func (e *Env) Environ(extra ...string) []string {
	return append(os.Environ(), extra...)
}

// Result is the outcome of running a command.
type Result struct {
	Stdout string
	Stderr string
	Code   int
}

// Combined returns stdout and stderr joined, for error messages.
func (r Result) Combined() string { return "stdout:\n" + r.Stdout + "\nstderr:\n" + r.Stderr }

// RunCmd runs bin with args in the test environment plus extra env entries.
// A non-exit error (binary missing etc.) fails the test.
func (e *Env) RunCmd(bin string, args []string, extra ...string) Result {
	e.t.Helper()
	return RunIn(e.t, "", e.Environ(extra...), bin, args...)
}

// Run is RunCmd with variadic args and no extra env.
func (e *Env) Run(bin string, args ...string) Result {
	e.t.Helper()
	return RunIn(e.t, "", e.Environ(), bin, args...)
}

// RunIn runs bin in dir (empty: the current directory) with env.
func RunIn(t *testing.T, dir string, env []string, bin string, args ...string) Result {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	r := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		r.Code = ee.ExitCode()
	default:
		t.Fatalf("run %s %q: %v", bin, args, err)
	}
	return r
}

// WriteFile writes content to path, creating parents.
func WriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// ReadFile returns the content of path or fails the test.
func ReadFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// PrependPath puts dir at the front of PATH for the rest of the test.
func PrependPath(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// ExeName appends .exe on Windows.
func ExeName(name string) string {
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		return name + ".exe"
	}
	return name
}

// ToolEnv returns the environment captured before tests modified it, for
// running the Go toolchain and external tools such as kind. Inherited git
// variables (GIT_DIR, GIT_INDEX_FILE, GIT_CONFIG_*, ... exported by git
// hooks) are removed so tools never act on another repository.
func ToolEnv(extra ...string) []string {
	return append(withoutGitVars(origEnv), extra...)
}

// CopyFile copies src to dst (mode 0700, parents created).
func CopyFile(t testing.TB, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o700); err != nil { //nolint:gosec // test helper writing executables into temp dirs
		t.Fatal(err)
	}
}

// RepoFile returns the content of a file relative to the repository root
// (slash-separated), e.g. "test/testdata/kubeconfig/user-sample.yaml".
func RepoFile(t testing.TB, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(ModuleRoot(t), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
