// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"

	"github.com/ideyedi/dkctl/internal/eksauth"
	"github.com/ideyedi/dkctl/internal/eksauth/fakests"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/standard"
	"github.com/ideyedi/dkctl/test/testenv"
)

// useSetup creates an isolated env with the AWS fixtures, a local git copy
// of test/testdata/standard-repo and a dkctl binary, and syncs it.
// userKubeconfig, when non-empty, is written to ~/.kube/config before the
// untouched-files snapshot.
func useSetup(t *testing.T, userKubeconfig ...string) (*testenv.Env, string, string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not found")
	}
	e := testenv.New(t)
	testenv.WriteFile(t, e.AWSConfig, testenv.RepoFile(t, "test/testdata/aws/config"))
	testenv.WriteFile(t, e.AWSCredentials, testenv.RepoFile(t, "test/testdata/aws/credentials"))
	for _, kc := range userKubeconfig {
		testenv.WriteFile(t, e.UserKubeconfig, kc)
	}
	e.AssertUntouched()
	// The fixture commits are unsigned: turn verification off explicitly
	// instead of relying on an empty embedded allowed_signers.
	e.DisableSignatureVerification()
	bin := dkctlBin(t)

	repo := filepath.Join(e.Root, "standard-repo")
	src := filepath.Join(testenv.ModuleRoot(t), "test", "testdata", "standard-repo")
	if err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		dst := filepath.Join(repo, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		testenv.CopyFile(t, path, dst)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "stable"},
		{"add", "-A"},
		{"-c", "user.name=dkctl-test", "-c", "user.email=dkctl-test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture"},
	} {
		c := exec.Command(git, args...)
		c.Dir = repo
		c.Env = e.GitEnv()
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	r := e.Run(bin, "config", "sync", "--repo", repo)
	if r.Code != 0 {
		t.Fatalf("config sync failed (exit %d):\n%s", r.Code, r.Combined())
	}
	return e, bin, repo
}

func currentContext(t *testing.T, path string) string {
	t.Helper()
	cfg, err := clientcmd.LoadFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.CurrentContext
}

func mustRun(t *testing.T, e *testenv.Env, bin string, args ...string) testenv.Result {
	t.Helper()
	r := e.Run(bin, args...)
	if r.Code != 0 {
		t.Fatalf("dkctl %v failed (exit %d):\n%s", args, r.Code, r.Combined())
	}
	return r
}

func TestUseSwitchesContextsAndKeepsRWAcrossSync(t *testing.T) {
	e, bin, _ := useSetup(t)
	kc := filepath.Join(e.DkctlHome, "kubeconfig")

	if got := currentContext(t, kc); got != "alpha-ro" {
		t.Fatalf("initial current-context = %q, want alpha-ro", got)
	}

	r := mustRun(t, e, bin, "use", "beta")
	if !strings.Contains(r.Stdout, "현재 컨텍스트: beta-ro (읽기전용, AWS 프로필 dkctl-beta-ro)") {
		t.Fatalf("unexpected stdout: %q", r.Stdout)
	}
	if got := currentContext(t, kc); got != "beta-ro" {
		t.Fatalf("current-context = %q", got)
	}

	r = mustRun(t, e, bin, "use", "alpha", "--rw")
	if !strings.Contains(r.Stderr, "[주의] 쓰기 권한 컨텍스트로 전환했습니다: alpha-rw (AWS 프로필 dkctl-alpha-rw). 읽기전용으로 돌아가려면 'dkctl use alpha'") {
		t.Fatalf("missing rw notice: %q", r.Stderr)
	}
	if got := currentContext(t, kc); got != "alpha-rw" {
		t.Fatalf("current-context = %q", got)
	}

	// rw survives a sync, and clusters warns about it.
	mustRun(t, e, bin, "config", "sync")
	if got := currentContext(t, kc); got != "alpha-rw" {
		t.Fatalf("sync reset rw current-context to %q", got)
	}
	r = mustRun(t, e, bin, "clusters")
	if !strings.Contains(r.Stderr, "[주의] 쓰기 권한 컨텍스트 유지 중: alpha-rw") {
		t.Fatalf("clusters did not warn: %q", r.Stderr)
	}
	var alphaRow string
	for _, l := range strings.Split(r.Stdout, "\n") {
		if strings.HasPrefix(l, "alpha ") {
			alphaRow = l
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(alphaRow), "rw") {
		t.Fatalf("CURRENT column for alpha is not rw:\n%s", r.Stdout)
	}
	if !strings.HasPrefix(r.Stdout, "NAME") || !strings.Contains(r.Stdout, "RO-PROFILE") {
		t.Fatalf("table header missing:\n%s", r.Stdout)
	}
	r = mustRun(t, e, bin, "clusters", "-o", "json")
	if !strings.Contains(r.Stdout, `"current": "rw"`) {
		t.Fatalf("json output lacks current rw:\n%s", r.Stdout)
	}

	// Errors.
	if r := e.Run(bin, "use", "beta", "--rw"); r.Code != 1 || !strings.Contains(r.Stderr, "쓰기(rw) 권한이 정의되어 있지 않습니다") {
		t.Fatalf("use beta --rw: exit %d\n%s", r.Code, r.Combined())
	}
	if r := e.Run(bin, "use", "nope"); r.Code != 1 || !strings.Contains(r.Stderr, `카탈로그에 없는 클러스터입니다: "nope". 사용 가능: `) {
		t.Fatalf("use nope: exit %d\n%s", r.Code, r.Combined())
	}
	// A context name instead of a cluster name gets the right command.
	if r := e.Run(bin, "use", "alpha-rw"); r.Code != 1 || !strings.Contains(r.Stderr, "클러스터 이름을 지정하세요: dkctl use alpha --rw") {
		t.Fatalf("use alpha-rw: exit %d\n%s", r.Code, r.Combined())
	}
	// No argument: a Korean usage error pointing at the cluster list.
	if r := e.Run(bin, "use"); r.Code != 1 || !strings.Contains(r.Stderr, "클러스터 이름을 지정하세요: dkctl use <cluster> [--rw] (목록: dkctl clusters)") {
		t.Fatalf("use without argument: exit %d\n%s", r.Code, r.Combined())
	}
}

// TestUseWaitsForStandardLock checks that `dkctl use` waits for a sync
// holding standard/.lock instead of failing or writing the kubeconfig
// concurrently (M4, 6.2.6).
func TestUseWaitsForStandardLock(t *testing.T) {
	e, bin, _ := useSetup(t)
	kc := filepath.Join(e.DkctlHome, "kubeconfig")
	l, err := standard.Lock(home.Paths{Root: e.DkctlHome}, 0)
	if err != nil {
		t.Fatal(err)
	}
	locked := true
	defer func() {
		if locked {
			l.Unlock()
		}
	}()

	type result struct {
		res     testenv.Result
		err     error
		elapsed time.Duration
	}
	done := make(chan result, 1)
	start := time.Now()
	go func() {
		cmd := exec.Command(bin, "use", "beta")
		cmd.Env = e.Environ()
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		r := result{res: testenv.Result{Stdout: out.String(), Stderr: errb.String()}, elapsed: time.Since(start)}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			r.res.Code = ee.ExitCode()
		} else {
			r.err = err
		}
		done <- r
	}()

	const hold = 800 * time.Millisecond
	select {
	case r := <-done:
		t.Fatalf("use returned while standard/.lock was held (after %v, exit %d, err %v)\n%s", r.elapsed, r.res.Code, r.err, r.res.Combined())
	case <-time.After(hold):
	}
	if got := currentContext(t, kc); got != "alpha-ro" {
		t.Fatalf("use changed current-context to %q while the lock was held", got)
	}
	l.Unlock()
	locked = false

	select {
	case r := <-done:
		if r.err != nil || r.res.Code != 0 {
			t.Fatalf("use after unlock: exit %d, err %v\n%s", r.res.Code, r.err, r.res.Combined())
		}
		if r.elapsed < hold {
			t.Fatalf("use finished after %v, before the lock was released", r.elapsed)
		}
		if !strings.Contains(r.res.Stdout, "현재 컨텍스트: beta-ro") {
			t.Fatalf("unexpected stdout: %q", r.res.Stdout)
		}
		// The wait is announced instead of looking like a hang.
		if !strings.Contains(r.res.Stderr, "다른 dkctl 작업(sync/apply)이 끝나기를 기다리는 중입니다(최대 30초)") {
			t.Fatalf("no waiting notice on stderr: %q", r.res.Stderr)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("use did not finish after the lock was released")
	}
	if got := currentContext(t, kc); got != "beta-ro" {
		t.Fatalf("current-context = %q, want beta-ro", got)
	}
}

func TestUsePreservesUserStateAcrossApply(t *testing.T) {
	e, bin, _ := useSetup(t, testenv.SampleUserKubeconfig)
	kc := filepath.Join(e.DkctlHome, "kubeconfig")
	mustRun(t, e, bin, "use", "alpha")

	// Namespace change on a dkctl context survives apply.
	mustRun(t, e, bin, "kubectl", "config", "set-context", "--current", "--namespace=team-x")
	// A user entry added to the dkctl kubeconfig (not dkctl-owned: its
	// user does not start with dkctl-) survives apply.
	mustRun(t, e, bin, "kubectl", "config", "set-cluster", "my-cluster", "--server=https://127.0.0.1:1")
	mustRun(t, e, bin, "kubectl", "config", "set-credentials", "my-user", "--token=not-a-secret")
	mustRun(t, e, bin, "kubectl", "config", "set-context", "mine", "--cluster=my-cluster", "--user=my-user")
	mustRun(t, e, bin, "config", "apply")
	cfg, err := clientcmd.LoadFromFile(kc)
	if err != nil {
		t.Fatal(err)
	}
	if ns := cfg.Contexts["alpha-ro"].Namespace; ns != "team-x" {
		t.Fatalf("namespace not preserved: %q", ns)
	}
	if _, ok := cfg.Contexts["mine"]; !ok {
		t.Fatal("user context in dkctl kubeconfig was dropped by apply")
	}
	if _, ok := cfg.Clusters["my-cluster"]; !ok {
		t.Fatal("user cluster in dkctl kubeconfig was dropped by apply")
	}
	if _, ok := cfg.AuthInfos["my-user"]; !ok {
		t.Fatal("user credentials in dkctl kubeconfig were dropped by apply")
	}
	if cfg.CurrentContext != "alpha-ro" {
		t.Fatalf("current-context changed by apply: %q", cfg.CurrentContext)
	}

	// current-context pointing at a context of the user's own kubeconfig
	// survives apply; use-context writes the dkctl kubeconfig, not the
	// user's file (5.5.3).
	userCfg, err := clientcmd.Load([]byte(testenv.SampleUserKubeconfig))
	if err != nil {
		t.Fatal(err)
	}
	var userCtx string
	for name := range userCfg.Contexts {
		userCtx = name
		break
	}
	if userCtx == "" {
		t.Fatal("sample user kubeconfig has no context")
	}
	before := testenv.ReadFile(t, e.UserKubeconfig)
	mustRun(t, e, bin, "kubectl", "config", "use-context", userCtx)
	mustRun(t, e, bin, "config", "apply")
	if got := currentContext(t, kc); got != userCtx {
		t.Fatalf("current-context %q not preserved, got %q", userCtx, got)
	}
	if testenv.ReadFile(t, e.UserKubeconfig) != before {
		t.Fatal("user kubeconfig was modified")
	}
}

// fakeAWS installs an `aws` script that records its arguments.
func fakeAWS(t *testing.T, dir string) string {
	t.Helper()
	record := filepath.Join(dir, "aws-args")
	script := "#!/bin/sh\necho \"$@\" >> '" + record + "'\nexit 0\n"
	testenv.WriteFile(t, filepath.Join(dir, "aws"), script)
	if err := os.Chmod(filepath.Join(dir, "aws"), 0o755); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	return record
}

func TestLoginDispatchesByProfileKind(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake aws script and pty need a Unix host")
	}
	e, bin, _ := useSetup(t)
	// Map the fixture clusters onto the AWS fixture profiles.
	testenv.WriteFile(t, filepath.Join(e.DkctlHome, "config.yaml"), `apiVersion: dkctl/v1
kind: UserConfig
standard:
  repo: ""
  ref: ""
profiles:
  alpha:
    ro: sso-session-direct
    rw: sso-legacy
  beta:
    ro: role-mfa
`)
	mustRun(t, e, bin, "config", "apply")
	binDir := filepath.Join(e.Root, "fakebin")
	record := fakeAWS(t, binDir)
	path := "PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH")

	// sso_session profile -> aws sso login --sso-session corp. The token
	// step then fails because the fake aws wrote no SSO cache.
	r := e.RunCmd(bin, []string{"login", "alpha"}, path)
	if got := strings.TrimSpace(testenv.ReadFile(t, record)); got != "sso login --sso-session corp" {
		t.Fatalf("aws args = %q\n%s", got, r.Combined())
	}
	if r.Code != 1 || !strings.Contains(r.Stderr, "SSO") {
		t.Fatalf("expected SSO failure after fake login, exit %d\n%s", r.Code, r.Combined())
	}

	// legacy SSO profile -> aws sso login --profile <root>.
	_ = os.Remove(record)
	r = e.RunCmd(bin, []string{"login", "alpha", "--rw"}, path)
	if got := strings.TrimSpace(testenv.ReadFile(t, record)); got != "sso login --profile sso-legacy" {
		t.Fatalf("aws args = %q\n%s", got, r.Combined())
	}

	// aws missing -> install hint, exit 1.
	r = e.RunCmd(bin, []string{"login", "alpha"}, "PATH="+filepath.Join(e.Root, "empty"))
	if r.Code != 1 || !strings.Contains(r.Stderr, "AWS CLI(aws)를 찾을 수 없습니다") {
		t.Fatalf("missing aws: exit %d\n%s", r.Code, r.Combined())
	}

	// assume-role + MFA: prompt on the terminal, then token and identity
	// through the fake STS.
	srv := fakests.New()
	defer srv.Close()
	r, tty := eksRunPTY(t, e, bin, []string{"login", "beta"}, eksMFACode+"\n", "AWS_ENDPOINT_URL_STS="+srv.URL)
	if r.Code != 0 {
		t.Fatalf("login beta: exit %d\n%s", r.Code, tty)
	}
	if !strings.Contains(r.Stdout, "로그인 완료: beta-ro (프로필 role-mfa)") || !strings.Contains(r.Stdout, "arn:aws:") {
		t.Fatalf("unexpected stdout: %q", r.Stdout)
	}
	if strings.Contains(r.Stdout+tty, eksMFACode) {
		t.Fatal("MFA code echoed in output")
	}
	if calls := srv.AssumeRoleCalls(); len(calls) != 1 || calls[0].TokenCode != eksMFACode {
		t.Fatalf("AssumeRole calls = %+v", calls)
	}
	// The cached credentials are reused without a prompt.
	r = e.RunCmd(bin, []string{"auth", "whoami", "--context", "beta-ro"}, "AWS_ENDPOINT_URL_STS="+srv.URL, "DKCTL_NONINTERACTIVE=1")
	if r.Code != 0 || !strings.Contains(r.Stdout, "Arn:") {
		t.Fatalf("whoami after login: exit %d\n%s", r.Code, r.Combined())
	}
	// beta's catalog account is the fake STS account: no warning.
	if strings.Contains(r.Stderr, "계정") {
		t.Fatalf("unexpected account warning: %q", r.Stderr)
	}
}

// tokenCreatedAt reads createdAt of a token cache file (plain JSON on Unix).
func tokenCreatedAt(t *testing.T, path string) string {
	t.Helper()
	var e struct {
		CreatedAt string `json:"createdAt"`
	}
	if err := json.Unmarshal([]byte(testenv.ReadFile(t, path)), &e); err != nil || e.CreatedAt == "" {
		t.Fatalf("token cache %s: %v", path, err)
	}
	return e.CreatedAt
}

// TestLoginRefreshesTokenAndChecksAccount: a second `dkctl login` issues a
// new token from the new credentials instead of serving the cached one
// (6.1.8), and login/whoami warn when the authenticated account is not the
// catalog account of the cluster.
func TestLoginRefreshesTokenAndChecksAccount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("MFA prompt needs a Unix pseudo-terminal")
	}
	e, bin, _ := useSetup(t)
	testenv.WriteFile(t, filepath.Join(e.DkctlHome, "config.yaml"), `apiVersion: dkctl/v1
kind: UserConfig
standard:
  repo: ""
  ref: ""
profiles:
  alpha:
    ro: role-mfa
  beta:
    ro: role-mfa
`)
	mustRun(t, e, bin, "config", "apply")
	srv := fakests.New()
	defer srv.Close()
	sts := "AWS_ENDPOINT_URL_STS=" + srv.URL
	tokPath := eksauth.TokenCachePath(home.Paths{Root: e.DkctlHome}, "role-mfa", "beta-eks", "us-west-2")

	r, tty := eksRunPTY(t, e, bin, []string{"login", "beta"}, eksMFACode+"\n", sts)
	if r.Code != 0 {
		t.Fatalf("first login: exit %d\n%s", r.Code, tty)
	}
	first := tokenCreatedAt(t, tokPath)
	if strings.Contains(tty, "계정(") {
		t.Fatalf("unexpected account warning: %q", tty)
	}
	time.Sleep(10 * time.Millisecond)
	r, tty = eksRunPTY(t, e, bin, []string{"login", "beta"}, eksMFACode+"\n", sts)
	if r.Code != 0 {
		t.Fatalf("second login: exit %d\n%s", r.Code, tty)
	}
	if calls := srv.AssumeRoleCalls(); len(calls) != 2 {
		t.Fatalf("each login must assume the role once: %d calls", len(calls))
	}
	if second := tokenCreatedAt(t, tokPath); second == first {
		t.Fatalf("second login served the cached token (createdAt %s)", first)
	}

	// alpha's catalog account (123456789012) is not the fake STS account.
	want := "경고: 클러스터 alpha의 계정(123456789012)과 인증된 계정(" + fakests.Account + ")이 다릅니다. 프로필 설정을 확인하세요."
	r, tty = eksRunPTY(t, e, bin, []string{"login", "alpha"}, eksMFACode+"\n", sts)
	if r.Code != 0 || !strings.Contains(tty, want) {
		t.Fatalf("login alpha: exit %d\n%s", r.Code, tty)
	}
	w := e.RunCmd(bin, []string{"auth", "whoami", "--context", "alpha-ro"}, sts, "DKCTL_NONINTERACTIVE=1")
	if w.Code != 0 || !strings.Contains(w.Stderr, want) {
		t.Fatalf("whoami alpha-ro: exit %d\n%s", w.Code, w.Combined())
	}
}

// TestAuthProfilesFailsOnUnusableProfiles: a required profile that exists
// but cannot be resolved (source_profile cycle) fails the check like a
// missing one, and a missing profile names the files that were read.
func TestAuthProfilesFailsOnUnusableProfiles(t *testing.T) {
	e, bin, _ := useSetup(t)
	testenv.WriteFile(t, filepath.Join(e.DkctlHome, "config.yaml"), `apiVersion: dkctl/v1
kind: UserConfig
standard:
  repo: ""
  ref: ""
profiles:
  alpha:
    ro: cycle-a
    rw: static
  beta:
    ro: static
`)
	r := e.Run(bin, "auth", "profiles")
	if r.Code != 1 || !strings.Contains(r.Stderr, "사용할 수 없는 프로필이 1개 있습니다") {
		t.Fatalf("cycle: exit %d\n%s", r.Code, r.Combined())
	}
	if strings.Contains(r.Stdout, "NO") {
		t.Fatalf("EXISTS column must use yes/no:\n%s", r.Stdout)
	}
	testenv.WriteFile(t, filepath.Join(e.DkctlHome, "config.yaml"), `apiVersion: dkctl/v1
kind: UserConfig
standard:
  repo: ""
  ref: ""
profiles:
  alpha:
    ro: no-such-profile
    rw: static
  beta:
    ro: static
`)
	r = e.Run(bin, "auth", "profiles")
	if r.Code != 1 || !strings.Contains(r.Stderr, "AWS 설정 파일에 없는 프로필이 1개 있습니다(확인한 파일: "+e.AWSConfig+", "+e.AWSCredentials+")") {
		t.Fatalf("missing: exit %d\n%s", r.Code, r.Combined())
	}
	if !strings.Contains(r.Stdout, "no-such-profile") || !strings.Contains(r.Stdout, " no ") {
		t.Fatalf("table:\n%s", r.Stdout)
	}
}
