// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"

	"github.com/ideyedi/dkctl/internal/eksauth"
	"github.com/ideyedi/dkctl/internal/eksauth/fakests"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/test/testenv"
)

const (
	eksRegion  = "ap-northeast-2"
	eksCluster = "dkctl-it"
	// eksMFACode is an MFA code that must never appear in dkctl output.
	eksMFACode = "907531"
	// eksStaticSecret is the secret key of the "static" fixture profile.
	eksStaticSecret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
)

// eksSetup creates an isolated environment with the AWS fixture profiles.
func eksSetup(t *testing.T) (*testenv.Env, string) {
	t.Helper()
	e := testenv.New(t)
	testenv.WriteFile(t, e.AWSConfig, testenv.RepoFile(t, "test/testdata/aws/config"))
	testenv.WriteFile(t, e.AWSCredentials, testenv.RepoFile(t, "test/testdata/aws/credentials"))
	e.AssertUntouched()
	return e, dkctlBin(t)
}

func eksTokenArgs(profile string, extra ...string) []string {
	return append([]string{"eks", "token", "--cluster-name", eksCluster, "--region", eksRegion, "--profile", profile}, extra...)
}

type eksExecCredential struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Status     struct {
		Token               string `json:"token"`
		ExpirationTimestamp string `json:"expirationTimestamp"`
	} `json:"status"`
}

// eksParse requires stdout to hold exactly one ExecCredential document.
func eksParse(t *testing.T, r testenv.Result) eksExecCredential {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(r.Stdout))
	var c eksExecCredential
	if err := dec.Decode(&c); err != nil {
		t.Fatalf("stdout is not an ExecCredential: %v\n%s", err, r.Combined())
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		t.Fatalf("stdout must contain exactly one JSON document\n%s", r.Combined())
	}
	if strings.TrimSpace(r.Stdout) != strings.TrimSpace(strings.SplitN(r.Stdout, "\n", 2)[0]) {
		t.Fatalf("stdout must be a single line\n%s", r.Combined())
	}
	if c.Kind != "ExecCredential" || !strings.HasPrefix(c.Status.Token, eksauth.TokenPrefix) {
		t.Fatalf("bad ExecCredential %+v", c)
	}
	if _, err := time.Parse(time.RFC3339, c.Status.ExpirationTimestamp); err != nil {
		t.Fatalf("expirationTimestamp %q: %v", c.Status.ExpirationTimestamp, err)
	}
	return c
}

func TestEKSTokenExecCredential(t *testing.T) {
	e, bin := eksSetup(t)
	info := `{"apiVersion":"client.authentication.k8s.io/v1beta1","kind":"ExecCredential","spec":{"interactive":false}}`
	r := e.RunCmd(bin, eksTokenArgs("static"), eksauth.EnvExecInfo+"="+info)
	if r.Code != 0 {
		t.Fatalf("exit %d\n%s", r.Code, r.Combined())
	}
	c := eksParse(t, r)
	if c.APIVersion != "client.authentication.k8s.io/v1beta1" {
		t.Fatalf("apiVersion %q must follow KUBERNETES_EXEC_INFO", c.APIVersion)
	}
	if strings.TrimSpace(r.Stderr) != "" {
		t.Fatalf("unexpected stderr: %q", r.Stderr)
	}
	raw, err := eksauth.DecodeToken(c.Status.Token)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Host != "sts."+eksRegion+".amazonaws.com" || q.Get("Action") != "GetCallerIdentity" ||
		q.Get("X-Amz-Expires") != "60" || !strings.Contains(q.Get("X-Amz-SignedHeaders"), "x-k8s-aws-id") {
		t.Fatalf("token URL: host=%s query keys=%v", u.Host, keys(q))
	}
	exp, _ := time.Parse(time.RFC3339, c.Status.ExpirationTimestamp)
	if d := time.Until(exp); d < 13*time.Minute || d > 14*time.Minute+5*time.Second {
		t.Fatalf("expiration in %v, want ~14m", d)
	}

	// Default apiVersion without KUBERNETES_EXEC_INFO, and cache reuse.
	r2 := e.Run(bin, eksTokenArgs("static")...)
	if r2.Code != 0 {
		t.Fatalf("exit %d\n%s", r2.Code, r2.Combined())
	}
	c2 := eksParse(t, r2)
	if c2.APIVersion != "client.authentication.k8s.io/v1" {
		t.Fatalf("default apiVersion %q", c2.APIVersion)
	}
	if c2.Status.Token != c.Status.Token || c2.Status.ExpirationTimestamp != c.Status.ExpirationTimestamp {
		t.Fatal("second call must reuse the cached token")
	}
}

func keys(q url.Values) []string {
	var out []string
	for k := range q {
		out = append(out, k)
	}
	return out
}

func TestEKSTokenParallel(t *testing.T) {
	e, bin := eksSetup(t)
	const n = 10
	results := make([]testenv.Result, n)
	var wg sync.WaitGroup
	env := e.Environ()
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cmd := exec.Command(bin, eksTokenArgs("static")...)
			cmd.Env = env
			var out, errb bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &errb
			err := cmd.Run()
			code := 0
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else if err != nil {
				code = -1
			}
			results[i] = testenv.Result{Stdout: out.String(), Stderr: errb.String(), Code: code}
		}(i)
	}
	wg.Wait()
	first := ""
	for i, r := range results {
		if r.Code != 0 {
			t.Fatalf("process %d exit %d\n%s", i, r.Code, r.Combined())
		}
		c := eksParse(t, r)
		if first == "" {
			first = c.Status.Token
		} else if c.Status.Token != first {
			t.Fatalf("process %d got a different token: signing must happen once", i)
		}
	}
	p := home.Paths{Root: e.DkctlHome}
	b, err := os.ReadFile(eksauth.TokenCachePath(p, "static", eksCluster, eksRegion))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && !json.Valid(b) {
		t.Fatal("token cache file is not valid JSON")
	}
}

func TestEKSTokenErrors(t *testing.T) {
	e, bin := eksSetup(t)
	srv := fakests.New()
	defer srv.Close()

	r := e.Run(bin, eksTokenArgs("nope")...)
	if r.Code != 1 || !strings.Contains(r.Stderr, "AWS 프로필 'nope'가 없습니다. 'dkctl auth profiles'로 필요한 프로필을 확인하세요.") || r.Stdout != "" {
		t.Fatalf("missing profile: %s", r.Combined())
	}

	r = e.Run(bin, eksTokenArgs("sso-legacy")...)
	if r.Code != 1 || !strings.Contains(r.Stderr, "SSO 세션이 만료되었습니다.") || !strings.Contains(r.Stderr, "aws sso login --profile sso-legacy") || r.Stdout != "" {
		t.Fatalf("sso without cache: %s", r.Combined())
	}

	// Non-interactive MFA: stdin is not a terminal here.
	sts := "AWS_ENDPOINT_URL_STS=" + srv.URL
	r = e.RunCmd(bin, eksTokenArgs("role-mfa"), sts)
	if r.Code != 1 || !strings.Contains(r.Stderr, "MFA 입력이 필요하지만 대화형 터미널이 아닙니다.") || r.Stdout != "" {
		t.Fatalf("non-interactive MFA: %s", r.Combined())
	}
	r = e.RunCmd(bin, eksTokenArgs("role-mfa"), sts, "DKCTL_NONINTERACTIVE=1")
	if r.Code != 1 || !strings.Contains(r.Stderr, "MFA 입력이 필요하지만") {
		t.Fatalf("DKCTL_NONINTERACTIVE: %s", r.Combined())
	}
	if n := len(srv.AssumeRoleCalls()); n != 0 {
		t.Fatalf("AssumeRole must not be called without MFA input (%d)", n)
	}
}

// eksRunPTY runs dkctl with stdin and stderr on a pseudo-terminal (echo
// off) and stdout captured separately; input is typed once the MFA prompt
// appears.
func eksRunPTY(t *testing.T, e *testenv.Env, bin string, args []string, input string, extra ...string) (testenv.Result, string) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("pty unavailable: %v", err)
	}
	defer ptmx.Close()
	if _, err := term.MakeRaw(int(tty.Fd())); err != nil { //nolint:gosec
		t.Fatal(err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = e.Environ(extra...)
	var out bytes.Buffer
	cmd.Stdin, cmd.Stderr, cmd.Stdout = tty, tty, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = tty.Close()
	var mu sync.Mutex
	var term bytes.Buffer
	prompted := make(chan struct{})
	// readerDone is closed when the PTY reader hits EOF/EIO, i.e. once
	// everything the child wrote to the terminal has been read.
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		buf := make([]byte, 4096)
		once := sync.Once{}
		for {
			n, err := ptmx.Read(buf)
			mu.Lock()
			term.Write(buf[:n])
			if strings.Contains(term.String(), "MFA 코드 입력 (") {
				once.Do(func() { close(prompted) })
			}
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	if input != "" {
		select {
		case <-prompted:
			_, _ = ptmx.Write([]byte(input))
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatal("MFA prompt did not appear")
		}
	}
	err = cmd.Wait()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	// Wait for the reader to drain the terminal: output written just
	// before exit (debug lines, a leaked secret) must be inspected too.
	select {
	case <-readerDone:
	case <-time.After(10 * time.Second):
		t.Fatal("pty reader did not reach EOF after the process exited")
	}
	mu.Lock()
	defer mu.Unlock()
	return testenv.Result{Stdout: out.String(), Stderr: term.String(), Code: code}, term.String()
}

// TestEKSRunPTYReadsAllOutput guards the PTY helper the secret-leak checks
// rely on: everything written right before the process exits must be in
// the returned terminal output.
func TestEKSRunPTYReadsAllOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pty tests need a Unix pseudo-terminal")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found")
	}
	e := testenv.New(t)
	script := `i=0; while [ $i -lt 3000 ]; do echo "line $i" >&2; i=$((i+1)); done; printf 'LAST-LINE' >&2`
	r, tty := eksRunPTY(t, e, sh, []string{"-c", script}, "")
	if r.Code != 0 {
		t.Fatalf("exit %d", r.Code)
	}
	if !strings.Contains(tty, "line 2999\n") || !strings.HasSuffix(tty, "LAST-LINE") {
		n := len(tty)
		t.Fatalf("terminal output truncated (%d bytes), tail %q", n, tty[max(0, n-64):])
	}
}

func TestEKSTokenMFAInteractiveAndNoSecretLeak(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pty tests need a Unix pseudo-terminal")
	}
	e, bin := eksSetup(t)
	srv := fakests.New()
	defer srv.Close()
	sts := "AWS_ENDPOINT_URL_STS=" + srv.URL

	r, ttyOut := eksRunPTY(t, e, bin, append([]string{"--log-level", "debug"}, eksTokenArgs("role-mfa")...), eksMFACode+"\n", sts)
	if r.Code != 0 {
		t.Fatalf("exit %d\n%s", r.Code, r.Combined())
	}
	c := eksParse(t, r)
	if !strings.Contains(ttyOut, "MFA 코드 입력 (arn:aws:iam::111122223333:mfa/example-user): ") {
		t.Fatalf("prompt missing on stderr: %q", ttyOut)
	}
	calls := srv.AssumeRoleCalls()
	if len(calls) != 1 || calls[0].TokenCode != eksMFACode {
		t.Fatalf("AssumeRole calls %+v", calls)
	}
	// Secrets must not appear on stderr at debug level (spec 12.4).
	body := strings.TrimPrefix(c.Status.Token, eksauth.TokenPrefix)
	for name, secret := range map[string]string{
		"token body":      body,
		"token body head": body[:24],
		"secret key":      fakests.SecretAccessKey,
		"session token":   fakests.SessionToken,
		"access key id":   fakests.AccessKeyID,
		"mfa code":        eksMFACode,
		"static secret":   eksStaticSecret,
	} {
		if strings.Contains(ttyOut, secret) {
			t.Errorf("%s leaked to stderr", name)
		}
	}
	if !strings.Contains(ttyOut, "sha256:") {
		t.Errorf("expected a token fingerprint in debug output: %q", ttyOut)
	}

	// The credential cache now holds the MFA session: a second process with
	// a cleared token cache and no terminal must not prompt again.
	p := home.Paths{Root: e.DkctlHome}
	if err := os.Remove(eksauth.TokenCachePath(p, "role-mfa", eksCluster, eksRegion)); err != nil {
		t.Fatal(err)
	}
	r2 := e.RunCmd(bin, eksTokenArgs("role-mfa"), sts, "DKCTL_NONINTERACTIVE=1")
	if r2.Code != 0 {
		t.Fatalf("cached MFA credentials not used: %s", r2.Combined())
	}
	if n := len(srv.AssumeRoleCalls()); n != 1 {
		t.Fatalf("AssumeRole called again (%d)", n)
	}
	// Static-key secrets never reach stderr either.
	r3 := e.Run(bin, append([]string{"--log-level", "debug"}, eksTokenArgs("static")...)...)
	if r3.Code != 0 {
		t.Fatal(r3.Combined())
	}
	c3 := eksParse(t, r3)
	if strings.Contains(r3.Stderr, eksStaticSecret) || strings.Contains(r3.Stderr, strings.TrimPrefix(c3.Status.Token, eksauth.TokenPrefix)) {
		t.Fatal("secret leaked at debug level")
	}
}

func TestEKSCacheClear(t *testing.T) {
	e, bin := eksSetup(t)
	if r := e.Run(bin, eksTokenArgs("static")...); r.Code != 0 {
		t.Fatal(r.Combined())
	}
	p := home.Paths{Root: e.DkctlHome}
	if _, err := os.Stat(eksauth.TokenCachePath(p, "static", eksCluster, eksRegion)); err != nil {
		t.Fatal(err)
	}
	if r := e.Run(bin, "cache", "clear"); r.Code != 0 {
		t.Fatal(r.Combined())
	}
	if _, err := os.Stat(p.CacheDir()); !os.IsNotExist(err) {
		t.Fatal("cache dir must be removed")
	}
}

// Cache files that are not 0600, are symlinks, or carry an unknown
// formatVersion are ignored and replaced (spec 6.1.6). Presigned tokens are
// deterministic within one second, so the checks look at the cache file,
// not at the token value.
func TestEKSTokenCacheProtection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file mode checks")
	}
	e, bin := eksSetup(t)
	p := home.Paths{Root: e.DkctlHome}
	path := eksauth.TokenCachePath(p, "static", eksCluster, eksRegion)
	run := func() {
		t.Helper()
		r := e.Run(bin, eksTokenArgs("static")...)
		if r.Code != 0 {
			t.Fatal(r.Combined())
		}
		eksParse(t, r)
	}
	run()

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	run()
	if fi, err := os.Lstat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("0644 cache must be discarded and rewritten as 0600: %v", err)
	}

	target := path + ".elsewhere"
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(target)
	run()
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		t.Fatal("symlinked cache must be replaced by a regular file")
	}
	if after, _ := os.ReadFile(target); !bytes.Equal(before, after) {
		t.Fatal("symlink target must not be written")
	}

	b, _ := os.ReadFile(path)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["formatVersion"] = 2
	b, _ = json.Marshal(m)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	run()
	b, _ = os.ReadFile(path)
	m = nil
	if err := json.Unmarshal(b, &m); err != nil || m["formatVersion"] != float64(1) {
		t.Fatalf("unknown formatVersion must be discarded and rewritten: %v %v", err, m["formatVersion"])
	}
}
