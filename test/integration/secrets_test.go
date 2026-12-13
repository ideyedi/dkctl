// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration

package integration

import (
	"encoding/pem"
	"errors"
	"html"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/internal/eksauth/fakests"
	"github.com/ideyedi/dkctl/test/testenv"
)

// Secrets placed in standard repository URLs. They must never reach logs,
// error messages, git stderr, state.json or `config status` (spec 12.4).
const (
	urlUser   = "dkctl-url-user"
	urlSecret = "url-secret-7f3c9a"
	urlQuery  = "qtoken=query-secret-51d2"
)

// assertNoSecrets fails when any of secrets appears in text.
func assertNoSecrets(t *testing.T, where, text string, secrets map[string]string) {
	t.Helper()
	for name, s := range secrets {
		if s != "" && strings.Contains(text, s) {
			t.Errorf("%s leaked to %s:\n%s", name, where, text)
		}
	}
}

var urlSecrets = map[string]string{
	"url password":     urlSecret,
	"url userinfo":     urlUser + ":" + urlSecret,
	"url query":        urlQuery,
	"url query secret": "query-secret-51d2",
}

// TestSyncDebugDoesNotLeakRepoURLSecrets runs `config sync` at debug level
// against repository URLs with userinfo and a query string: an unreachable
// one (network failure, exit 10) and a local HTTPS git server (success).
// stderr, stdout, state.json and `config status` must only show the
// redacted URL (spec 12.4, M4).
func TestSyncDebugDoesNotLeakRepoURLSecrets(t *testing.T) {
	e, bin, repo := useSetup(t)
	p := filepath.Join(e.DkctlHome, "standard", "state.json")
	stateBefore := testenv.ReadFile(t, p)

	check := func(where string, r testenv.Result) {
		t.Helper()
		assertNoSecrets(t, where+" stderr", r.Stderr, urlSecrets)
		assertNoSecrets(t, where+" stdout", r.Stdout, urlSecrets)
	}

	t.Run("unreachable", func(t *testing.T) {
		u := "https://" + urlUser + ":" + urlSecret + "@127.0.0.1:1/std/x.git?" + urlQuery
		r := e.Run(bin, "--log-level", "debug", "config", "sync", "--repo", u)
		if r.Code != 10 {
			t.Fatalf("sync to an unreachable repo: exit %d, want 10\n%s", r.Code, r.Combined())
		}
		check("failed sync", r)
		if got := testenv.ReadFile(t, p); got != stateBefore {
			t.Fatalf("failed sync changed state.json:\n%s", got)
		}
		st := e.Run(bin, "--log-level", "debug", "config", "status")
		if st.Code != 0 {
			t.Fatalf("config status: exit %d\n%s", st.Code, st.Combined())
		}
		check("config status", st)
	})

	t.Run("https", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("git http-backend CGI server is only exercised on Unix")
		}
		srvURL := gitHTTPSServer(t, e, repo)
		su, err := url.Parse(srvURL)
		if err != nil {
			t.Fatal(err)
		}
		// git appends /info/refs?service=... to the repository URL, so a
		// query string cannot be part of a working URL; userinfo can.
		u := "https://" + urlUser + ":" + urlSecret + "@" + su.Host + "/git/std.git"
		r := e.Run(bin, "--log-level", "debug", "config", "sync", "--repo", u)
		if r.Code != 0 {
			t.Fatalf("sync over https: exit %d\n%s", r.Code, r.Combined())
		}
		check("https sync", r)
		state := testenv.ReadFile(t, p)
		assertNoSecrets(t, "state.json", state, urlSecrets)
		assertNoSecrets(t, "state.json", state, map[string]string{"url user": urlUser})
		if !strings.Contains(state, "https://***@"+su.Host+"/git/std.git") {
			t.Fatalf("state.json does not hold the redacted URL:\n%s", state)
		}
		for _, args := range [][]string{{"config", "status"}, {"config", "sync"}, {"config", "status"}} {
			r := e.Run(bin, append([]string{"--log-level", "debug"}, args...)...)
			if r.Code != 0 {
				t.Fatalf("dkctl %v: exit %d\n%s", args, r.Code, r.Combined())
			}
			check(strings.Join(args, " "), r)
			assertNoSecrets(t, strings.Join(args, " ")+" output", r.Stdout+r.Stderr, map[string]string{"url user": urlUser})
		}
	})
}

// gitHTTPSServer serves a bare clone of repo at <url>/git/std.git through
// git http-backend over TLS. GIT_SSL_CAINFO is set for the rest of the
// test so dkctl's git trusts the test certificate.
func gitHTTPSServer(t *testing.T, e *testenv.Env, repo string) string {
	t.Helper()
	root := filepath.Join(e.Root, "git-http")
	bare := filepath.Join(root, "std.git")
	gitIn(t, e, "", "clone", "-q", "--bare", repo, bare)
	gitIn(t, e, bare, "config", "http.receivepack", "false")
	execPath := strings.TrimSpace(gitIn(t, e, "", "--exec-path"))
	backend := filepath.Join(execPath, "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skipf("git http-backend not available: %v", err)
	}
	h := &cgi.Handler{
		Path: backend,
		Root: "/git",
		Env: []string{
			"GIT_PROJECT_ROOT=" + root,
			"GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=" + e.GitConfig,
			"HOME=" + e.Home,
		},
	}
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	ca := filepath.Join(e.Root, "git-http-ca.pem")
	testenv.WriteFile(t, ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	t.Setenv("GIT_SSL_CAINFO", ca)
	return srv.URL
}

// gitIn runs a test git command in dir and returns stdout.
func gitIn(t *testing.T, e *testenv.Env, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = e.GitEnv()
	out, err := c.Output()
	if err != nil {
		var stderr []byte
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			stderr = ee.Stderr
		}
		t.Fatalf("git %v: %v\n%s", args, err, stderr)
	}
	return string(out)
}

// TestLoginWhoamiDebugDoesNotLeakCredentials runs `login` for an
// assume-role + MFA profile and `auth whoami` at debug level through the
// fake STS: the secret key, session token, MFA code and full access key id
// must not appear in any output (spec 12.4, M4).
func TestLoginWhoamiDebugDoesNotLeakCredentials(t *testing.T) {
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
  beta:
    ro: role-mfa
`)
	mustRun(t, e, bin, "config", "apply")
	srv := fakests.New()
	defer srv.Close()
	sts := "AWS_ENDPOINT_URL_STS=" + srv.URL
	secrets := map[string]string{
		"secret access key": fakests.SecretAccessKey,
		"session token":     fakests.SessionToken,
		"access key id":     fakests.AccessKeyID,
		"mfa code":          eksMFACode,
		"static secret":     eksStaticSecret,
	}

	r, tty := eksRunPTY(t, e, bin, []string{"--log-level", "debug", "login", "beta"}, eksMFACode+"\n", sts)
	if r.Code != 0 {
		t.Fatalf("login beta: exit %d\n%s", r.Code, tty)
	}
	if !strings.Contains(r.Stdout, "로그인 완료: beta-ro") {
		t.Fatalf("unexpected stdout: %q", r.Stdout)
	}
	if calls := srv.AssumeRoleCalls(); len(calls) != 1 || calls[0].TokenCode != eksMFACode {
		t.Fatalf("AssumeRole calls = %+v", calls)
	}
	assertNoSecrets(t, "login stdout", r.Stdout, secrets)
	assertNoSecrets(t, "login terminal", tty, secrets)

	w := e.RunCmd(bin, []string{"--log-level", "debug", "auth", "whoami", "--context", "beta-ro"}, sts, "DKCTL_NONINTERACTIVE=1")
	if w.Code != 0 || !strings.Contains(w.Stdout, "Arn:") {
		t.Fatalf("whoami: exit %d\n%s", w.Code, w.Combined())
	}
	assertNoSecrets(t, "whoami stdout", w.Stdout, secrets)
	assertNoSecrets(t, "whoami stderr", w.Stderr, secrets)

	// An STS endpoint (a proxy or emulator set with AWS_ENDPOINT_URL_STS)
	// that quotes the signed request in its error message: the cached
	// session token, signature and credential scope must not be echoed
	// into the error or the debug log.
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(http.StatusForbidden)
		msg := "The request signature we calculated does not match. Canonical request: POST / x-amz-security-token:" +
			r.Header.Get("X-Amz-Security-Token") + " Authorization: " + r.Header.Get("Authorization") +
			" X-Amz-Credential=" + fakests.AccessKeyID + "/20261212/us-east-1/sts/aws4_request&X-Amz-Signature=0123456789abcdef0123456789abcdef&X-Amz-Security-Token=" + url.QueryEscape(fakests.SessionToken)
		_, _ = w.Write([]byte(`<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>SignatureDoesNotMatch</Code><Message>` + html.EscapeString(msg) + `</Message></Error><RequestId>00000000-0000-0000-0000-000000000005</RequestId></ErrorResponse>`))
	}))
	defer echo.Close()
	w = e.RunCmd(bin, []string{"--log-level", "debug", "auth", "whoami", "--context", "beta-ro"}, "AWS_ENDPOINT_URL_STS="+echo.URL, "DKCTL_NONINTERACTIVE=1")
	if w.Code != 1 || !strings.Contains(w.Stderr, "STS GetCallerIdentity: SignatureDoesNotMatch (HTTP 403)") {
		t.Fatalf("whoami against the echoing endpoint: exit %d\n%s", w.Code, w.Combined())
	}
	echoed := map[string]string{
		"session token (query)": url.QueryEscape(fakests.SessionToken),
		"signature":             "0123456789abcdef0123456789abcdef",
	}
	for k, v := range secrets {
		echoed[k] = v
	}
	assertNoSecrets(t, "whoami stderr (echoing STS)", w.Stderr, echoed)
	assertNoSecrets(t, "whoami stdout (echoing STS)", w.Stdout, echoed)
}
