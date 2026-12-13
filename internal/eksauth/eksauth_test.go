// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"

	"github.com/ideyedi/dkctl/internal/awsprof"
	"github.com/ideyedi/dkctl/internal/eksauth/fakests"
	"github.com/ideyedi/dkctl/internal/home"
)

const (
	testRegion  = "ap-northeast-2"
	testEKSName = "dkctl-test"
)

func fixtureFiles() *awsprof.Files {
	dir := filepath.Join("..", "..", "test", "testdata", "aws")
	abs, _ := filepath.Abs(dir)
	return &awsprof.Files{Config: filepath.Join(abs, "config"), Credentials: filepath.Join(abs, "credentials")}
}

// isolate keeps the SDK away from the developer's files and from IMDS.
func isolate(t *testing.T) home.Paths {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_ENDPOINT_URL_STS", "")
	t.Setenv("AWS_ENDPOINT_URL", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv(EnvNonInteractive, "")
	f := fixtureFiles()
	t.Setenv("AWS_CONFIG_FILE", f.Config)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", f.Credentials)
	return home.Paths{Root: filepath.Join(h, ".dkctl")}
}

func newIssuer(p home.Paths, stderr io.Writer) *Issuer {
	return &Issuer{
		Paths:      p,
		AWSFiles:   fixtureFiles(),
		Stderr:     stderr,
		Stdin:      strings.NewReader(""),
		IsTerminal: func() bool { return false },
	}
}

func staticCfg() aws.Config {
	return aws.Config{
		Region:      testRegion,
		Credentials: credentials.NewStaticCredentialsProvider("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", ""),
	}
}

func TestPresignTokenFormat(t *testing.T) {
	isolate(t)
	tok, err := Presign(context.Background(), staticCfg(), testEKSName)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok, TokenPrefix) {
		t.Fatalf("prefix: %s", TokenFingerprint(tok))
	}
	raw, err := DecodeToken(tok)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "sts."+testRegion+".amazonaws.com" {
		t.Errorf("host %q (regional STS endpoint expected)", u.Host)
	}
	q := u.Query()
	if q.Get("Action") != "GetCallerIdentity" {
		t.Errorf("Action=%q", q.Get("Action"))
	}
	if q.Get("X-Amz-Expires") != "60" {
		t.Errorf("X-Amz-Expires=%q", q.Get("X-Amz-Expires"))
	}
	if !strings.Contains(q.Get("X-Amz-SignedHeaders"), "x-k8s-aws-id") {
		t.Errorf("SignedHeaders=%q", q.Get("X-Amz-SignedHeaders"))
	}
	if q.Get("X-Amz-Signature") == "" || q.Get("X-Amz-Credential") == "" {
		t.Error("not signed")
	}
	if strings.ContainsAny(strings.TrimPrefix(tok, TokenPrefix), "=+/") {
		t.Error("token must be unpadded base64url")
	}
}

func TestExpiration(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	if got := Expiration(now, false, time.Time{}); !got.Equal(now.Add(14 * time.Minute)) {
		t.Errorf("static creds: %v", got)
	}
	if got := Expiration(now, true, now.Add(5*time.Minute)); !got.Equal(now.Add(4 * time.Minute)) {
		t.Errorf("creds in 5m: %v", got)
	}
	if got := Expiration(now, true, now.Add(time.Hour)); !got.Equal(now.Add(14 * time.Minute)) {
		t.Errorf("creds in 1h: %v", got)
	}
}

func TestFingerprintAndRedaction(t *testing.T) {
	tok := TokenPrefix + "aHR0cHM6Ly9zdHMuZXhhbXBsZQ"
	fp := TokenFingerprint(tok)
	if strings.Contains(fp, "aHR0") || !strings.HasPrefix(fp, "k8s-aws-v1.…(len=") || !strings.Contains(fp, "sha256:") {
		t.Fatalf("fingerprint %q", fp)
	}
	if got := RedactAccessKeyID("AKIAIOSFODNN7EXAMPLE"); got != "AKIA************MPLE" {
		t.Fatalf("redact %q", got)
	}
	if got := RedactAccessKeyID("short"); got != "*****" {
		t.Fatalf("redact short %q", got)
	}
}

func TestExecInfoAndCredentialOutput(t *testing.T) {
	info, err := ParseExecInfo("")
	if err != nil || info.APIVersion != DefaultExecAPIVersion || info.Interactive != nil {
		t.Fatalf("%+v %v", info, err)
	}
	info, err = ParseExecInfo(`{"apiVersion":"client.authentication.k8s.io/v1beta1","kind":"ExecCredential","spec":{"interactive":false}}`)
	if err != nil || info.APIVersion != "client.authentication.k8s.io/v1beta1" || info.Interactive == nil || *info.Interactive {
		t.Fatalf("%+v %v", info, err)
	}
	if _, err := ParseExecInfo(`{"apiVersion":"foo/v1"}`); err == nil || err.Error() != `KUBERNETES_EXEC_INFO의 apiVersion을 지원하지 않습니다: "foo/v1"` {
		t.Fatalf("foreign apiVersion: %v", err)
	}
	if _, err := ParseExecInfo(`{`); err == nil {
		t.Fatal("expected error for bad json")
	}
	var buf bytes.Buffer
	exp := time.Date(2026, 12, 12, 10, 14, 0, 0, time.UTC)
	if err := WriteExecCredential(&buf, info.APIVersion, "k8s-aws-v1.abc", exp); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	dec := json.NewDecoder(&buf)
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	if dec.More() {
		t.Fatal("more than one JSON document")
	}
	if m["apiVersion"] != "client.authentication.k8s.io/v1beta1" || m["kind"] != "ExecCredential" {
		t.Fatalf("%v", m)
	}
	st := m["status"].(map[string]any)
	if st["token"] != "k8s-aws-v1.abc" || st["expirationTimestamp"] != "2026-12-12T10:14:00Z" {
		t.Fatalf("status %v", st)
	}
}

func TestInteractive(t *testing.T) {
	isolate(t)
	yes, no := true, false
	i := &Issuer{IsTerminal: func() bool { return true }, DisableCache: true}
	if !i.Interactive() {
		t.Fatal("terminal should be interactive")
	}
	i.ExecInfo.Interactive = &no
	if i.Interactive() {
		t.Fatal("spec.interactive=false must win")
	}
	i.ExecInfo.Interactive = &yes
	t.Setenv(EnvNonInteractive, "1")
	if i.Interactive() {
		t.Fatal("DKCTL_NONINTERACTIVE=1 must win")
	}
	t.Setenv(EnvNonInteractive, "")
	i.IsTerminal = func() bool { return false }
	if i.Interactive() {
		t.Fatal("non-terminal stdin is not interactive")
	}
}

func TestTokenCacheReuse(t *testing.T) {
	p := isolate(t)
	now := time.Now()
	iss := newIssuer(p, io.Discard)
	iss.Now = func() time.Time { return now }
	req := Request{EKSName: testEKSName, Region: testRegion, Profile: "static"}
	t1, err := iss.Token(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if t1.FromCache || !t1.Expiration.Equal(now.Add(14*time.Minute).UTC().Truncate(time.Second)) {
		t.Fatalf("first token %+v", t1.Expiration)
	}
	// Same process clock: cache hit, identical token.
	iss2 := newIssuer(p, io.Discard)
	iss2.Now = func() time.Time { return now.Add(10 * time.Minute) }
	t2, err := iss2.Token(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !t2.FromCache || t2.Value != t1.Value || !t2.Expiration.Equal(t1.Expiration) {
		t.Fatal("expected cache hit with identical token and expiration")
	}
	// Less than 60s left: re-issue.
	iss3 := newIssuer(p, io.Discard)
	iss3.Now = func() time.Time { return now.Add(13*time.Minute + 30*time.Second) }
	t3, err := iss3.Token(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if t3.FromCache {
		t.Fatal("expected a new token when <60s remain")
	}
	// Different cluster: different cache file.
	other := req
	other.EKSName = "other"
	if TokenCachePath(p, other.Profile, other.EKSName, other.Region) == TokenCachePath(p, req.Profile, req.EKSName, req.Region) {
		t.Fatal("cache key collision")
	}
}

func writeTokenCache(t *testing.T, p home.Paths, req Request, exp time.Time, mutate func(*tokenEntry)) string {
	t.Helper()
	e := tokenEntry{FormatVersion: cacheFormatVersion, Token: TokenPrefix + "cached", Expiration: exp, Profile: req.Profile, EKSName: req.EKSName, Region: req.Region}
	if mutate != nil {
		mutate(&e)
	}
	s := newCacheStore(p, io.Discard)
	path := TokenCachePath(p, req.Profile, req.EKSName, req.Region)
	if err := s.write(path, e); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCacheProtection(t *testing.T) {
	req := Request{EKSName: testEKSName, Region: testRegion, Profile: "static"}
	future := time.Now().Add(10 * time.Minute)

	t.Run("valid", func(t *testing.T) {
		p := isolate(t)
		writeTokenCache(t, p, req, future, nil)
		tok, err := newIssuer(p, io.Discard).Token(context.Background(), req)
		if err != nil || !tok.FromCache || tok.Value != TokenPrefix+"cached" {
			t.Fatalf("expected cached token: %+v %v", tok.FromCache, err)
		}
	})
	t.Run("unknown-format", func(t *testing.T) {
		p := isolate(t)
		path := writeTokenCache(t, p, req, future, func(e *tokenEntry) { e.FormatVersion = 99 })
		tok, err := newIssuer(p, io.Discard).Token(context.Background(), req)
		if err != nil || tok.FromCache {
			t.Fatalf("unknown format must be discarded: %v", err)
		}
		_ = path
	})
	t.Run("corrupt", func(t *testing.T) {
		p := isolate(t)
		path := writeTokenCache(t, p, req, future, nil)
		if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		tok, err := newIssuer(p, io.Discard).Token(context.Background(), req)
		if err != nil || tok.FromCache {
			t.Fatalf("corrupt cache must be discarded: %v", err)
		}
	})
	if runtime.GOOS == "windows" {
		t.Run("dpapi-tamper", func(t *testing.T) {
			p := isolate(t)
			path := writeTokenCache(t, p, req, future, nil)
			b, _ := os.ReadFile(path)
			if bytes.Contains(b, []byte("cached")) {
				t.Fatal("cache file must be encrypted on Windows")
			}
			b[len(b)/2] ^= 0xff
			if err := os.WriteFile(path, b, 0o600); err != nil {
				t.Fatal(err)
			}
			tok, err := newIssuer(p, io.Discard).Token(context.Background(), req)
			if err != nil || tok.FromCache {
				t.Fatalf("tampered cache must be discarded: %v", err)
			}
		})
		return
	}
	t.Run("mode-0644", func(t *testing.T) {
		p := isolate(t)
		path := writeTokenCache(t, p, req, future, nil)
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		tok, err := newIssuer(p, &stderr).Token(context.Background(), req)
		if err != nil || tok.FromCache {
			t.Fatalf("0644 cache must be ignored: %v", err)
		}
		if got := stderr.String(); got != "경고: 안전하지 않은 캐시 파일을 무시했습니다: "+path+"\n" {
			t.Fatalf("stderr %q", got)
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("expected the insecure file to be replaced by a 0600 file: %v", err)
		}
	})
	t.Run("symlink", func(t *testing.T) {
		p := isolate(t)
		path := writeTokenCache(t, p, req, future, nil)
		target := path + ".real"
		if err := os.Rename(path, target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		s := newCacheStore(p, io.Discard)
		var e tokenEntry
		if s.read(path, &e) {
			t.Fatal("symlinked cache file must be ignored")
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("symlink should be removed")
		}
		if _, err := os.Stat(target); err != nil {
			t.Fatal("symlink target must not be touched")
		}
	})
	t.Run("insecure-dir", func(t *testing.T) {
		p := isolate(t)
		if err := os.MkdirAll(p.CacheDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p.CacheDir(), 0o777); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		iss := newIssuer(p, &stderr)
		tok, err := iss.Token(context.Background(), req)
		if err != nil || tok.FromCache {
			t.Fatal(err)
		}
		if !strings.Contains(stderr.String(), "안전하지 않아") {
			t.Fatalf("expected warning, got %q", stderr.String())
		}
		if _, err := os.Stat(TokenCachePath(p, req.Profile, req.EKSName, req.Region)); err == nil {
			t.Fatal("cache must not be written in an insecure directory")
		}
	})
	t.Run("insecure-home", func(t *testing.T) {
		p := isolate(t)
		if err := os.MkdirAll(p.Root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p.Root, 0o777); err != nil { //nolint:gosec // the insecure home under test
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		if _, err := newIssuer(p, &stderr).Token(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr.String(), "dkctl 홈 디렉터리가 안전하지 않아") || !strings.Contains(stderr.String(), "kubeconfig의 exec 명령과 k9s 플러그인") {
			t.Fatalf("expected a home warning, got %q", stderr.String())
		}
		// Nothing is created inside an unsafe home.
		if _, err := os.Lstat(p.CacheDir()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cache dir created in an insecure home: %v", err)
		}
	})
	t.Run("symlinked-cache-dir", func(t *testing.T) {
		p := isolate(t)
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.MkdirAll(elsewhere, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(p.Root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, p.CacheDir()); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		if _, err := newIssuer(p, &stderr).Token(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr.String(), "캐시 디렉터리가 심볼릭 링크라") {
			t.Fatalf("expected a symlink warning, got %q", stderr.String())
		}
		if ents, _ := os.ReadDir(elsewhere); len(ents) != 0 {
			t.Fatalf("cache written through the symlink: %v", ents)
		}
	})
	// A symlinked cache/eks or cache/aws is refused like cache/ itself.
	for _, sub := range []string{"eks", "aws"} {
		t.Run("symlinked-cache-"+sub, func(t *testing.T) {
			p := isolate(t)
			elsewhere := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.MkdirAll(elsewhere, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(p.CacheDir(), 0o700); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(p.CacheDir(), sub)
			if err := os.Symlink(elsewhere, link); err != nil {
				t.Skipf("symlink: %v", err)
			}
			var stderr bytes.Buffer
			if _, err := newIssuer(p, &stderr).Token(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if want := "경고: 캐시 디렉터리가 심볼릭 링크라 토큰·자격증명 캐시를 쓰지 않습니다: " + link + "\n"; !strings.Contains(stderr.String(), want) {
				t.Fatalf("expected %q, got %q", want, stderr.String())
			}
			if ents, _ := os.ReadDir(elsewhere); len(ents) != 0 {
				t.Fatalf("cache written through the symlink: %v", ents)
			}
		})
	}
}

// shortCfgLoader returns static-looking credentials with the given
// lifetimes, one per call.
func shortCfgLoader(t *testing.T, lifetimes ...time.Duration) (LoadConfigFunc, *int) {
	calls := 0
	return func(ctx context.Context, _ ...func(*config.LoadOptions) error) (aws.Config, error) {
		d := lifetimes[min(calls, len(lifetimes)-1)]
		calls++
		exp := time.Now().Add(d)
		prov := aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "ASIAIOSFODNN7EXAMPLE", SecretAccessKey: "x", SessionToken: "y", CanExpire: true, Expires: exp}, nil
		})
		return aws.Config{Region: testRegion, Credentials: aws.NewCredentialsCache(prov)}, nil
	}, &calls
}

func TestCredentialExpiryBoundaries(t *testing.T) {
	cases := []struct {
		name      string
		profile   string
		lifetimes []time.Duration
		wantErr   string
		wantLoads int
	}{
		{"3m-ok", "static", []time.Duration{3*time.Minute + 5*time.Second}, "", 1},
		{"2m-refresh-fails", "static", []time.Duration{2 * time.Minute, 2 * time.Minute}, "AWS 자격증명의 남은 유효시간이 너무 짧습니다(1", 2},
		{"1m-refresh-fails", "static", []time.Duration{time.Minute, time.Minute}, "AWS 자격증명의 남은 유효시간이 너무 짧습니다(", 2},
		{"1m-refresh-ok", "static", []time.Duration{time.Minute, time.Hour}, "", 2},
		{"expired", "static", []time.Duration{-time.Minute, -time.Minute}, "AWS 자격증명의 남은 유효시간이 너무 짧습니다(0초). 'dkctl login prod --rw'로 다시 로그인하세요.", 2},
		{"sso-refresh-fails", "sso-legacy", []time.Duration{2 * time.Minute, 2 * time.Minute}, "초). 'dkctl login prod --rw'로 다시 로그인하세요.", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := isolate(t)
			req := Request{EKSName: testEKSName, Region: testRegion, Profile: c.profile, Cluster: "prod", RW: true}
			load, calls := shortCfgLoader(t, c.lifetimes...)
			iss := newIssuer(p, io.Discard)
			iss.LoadConfig = load
			tok, err := iss.Token(context.Background(), req)
			if *calls != c.wantLoads {
				t.Errorf("config loads=%d want %d", *calls, c.wantLoads)
			}
			if c.wantErr != "" {
				if !errors.Is(err, ErrCredsTooShort) || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("want too-short error with %q, got %v", c.wantErr, err)
				}
				// Spec 6.1.4's sentence comes first, verbatim.
				msg := err.Error()
				if !regexp.MustCompile(`^AWS 자격증명의 남은 유효시간이 너무 짧습니다\(\d+초\)\. 'dkctl login prod --rw'로 다시 로그인하세요\.`).MatchString(msg) {
					t.Fatalf("not the spec message: %s", msg)
				}
				// dkctl login does not refresh static or credential_process
				// credentials: a second line points at the credential source.
				if hasSource := strings.Contains(msg, "\n이 프로필은 자격증명 공급원(정적 키, credential_process 등)에서"); hasSource != (c.profile == "static") {
					t.Fatalf("credential source line for %s: %s", c.profile, msg)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tok.Expiration.Before(time.Now().Add(minTokenValidity - time.Second)) {
				t.Fatalf("token expires too soon: %v", tok.Expiration)
			}
		})
	}
}

func TestLoginHint(t *testing.T) {
	for _, c := range []struct {
		req  Request
		want string
	}{
		{Request{EKSName: "prod-eks", Cluster: "prod"}, "dkctl login prod"},
		{Request{EKSName: "prod-eks", Cluster: "prod", RW: true}, "dkctl login prod --rw"},
		// Old kubeconfigs carry no dkctl cluster name: never the EKS name.
		{Request{EKSName: "prod-eks", RW: true}, "dkctl login <cluster>"},
	} {
		if got := c.req.loginHint(); got != c.want {
			t.Errorf("%+v: %q want %q", c.req, got, c.want)
		}
	}
}

func TestProfileErrors(t *testing.T) {
	p := isolate(t)
	iss := newIssuer(p, io.Discard)
	_, err := iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "nope"})
	if !errors.Is(err, ErrProfileNotFound) || err.Error() != "AWS 프로필 'nope'가 없습니다. 'dkctl auth profiles'로 필요한 프로필을 확인하세요." {
		t.Fatalf("got %v", err)
	}
	_, err = iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "broken-source"})
	if !errors.Is(err, ErrProfileNotFound) || err.Error() != "AWS 프로필 'broken-source'의 source_profile 'no-such-profile'가 없습니다. 'dkctl auth profiles'로 필요한 프로필을 확인하세요." {
		t.Fatalf("got %v", err)
	}
}

func TestSSOWithoutCache(t *testing.T) {
	for _, prof := range []string{"sso-legacy", "sso-session-direct", "role-from-sso"} {
		t.Run(prof, func(t *testing.T) {
			p := isolate(t)
			iss := newIssuer(p, io.Discard)
			_, err := iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: prof, Cluster: "prod"})
			if !errors.Is(err, ErrSSOExpired) {
				t.Fatalf("want SSO error, got %v", err)
			}
			if !strings.HasPrefix(err.Error(), "SSO 세션이 만료되었습니다. 'dkctl login prod' 또는 'aws sso login --profile ") {
				t.Fatalf("message %q", err.Error())
			}
		})
	}
}

func TestMFANonInteractive(t *testing.T) {
	p := isolate(t)
	srv := fakests.New()
	defer srv.Close()
	t.Setenv("AWS_ENDPOINT_URL_STS", srv.URL)
	iss := newIssuer(p, io.Discard)
	_, err := iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "role-mfa", Cluster: "prod"})
	if !errors.Is(err, ErrMFARequired) || err.Error() != "MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 먼저 'dkctl login prod'를 실행하세요." {
		t.Fatalf("got %v", err)
	}
	_, err = iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "role-mfa", Cluster: "prod", RW: true})
	if !errors.Is(err, ErrMFARequired) || err.Error() != "MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 먼저 'dkctl login prod --rw'를 실행하세요." {
		t.Fatalf("rw: got %v", err)
	}
	_, err = iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "role-mfa"})
	if !errors.Is(err, ErrMFARequired) || err.Error() != "MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 먼저 'dkctl login <cluster>'를 실행하세요." {
		t.Fatalf("without cluster: got %v", err)
	}
	if n := len(srv.AssumeRoleCalls()); n != 0 {
		t.Fatalf("AssumeRole must not be called, got %d", n)
	}
}

func TestMFAInteractiveCachesCredentials(t *testing.T) {
	p := isolate(t)
	srv := fakests.New()
	defer srv.Close()
	t.Setenv("AWS_ENDPOINT_URL_STS", srv.URL)
	var stderr bytes.Buffer
	iss := newIssuer(p, &stderr)
	iss.IsTerminal = func() bool { return true }
	iss.Stdin = strings.NewReader("123456\n")
	req := Request{EKSName: testEKSName, Region: testRegion, Profile: "role-mfa"}
	if _, err := iss.Token(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "MFA 코드 입력 (arn:aws:iam::111122223333:mfa/example-user): ") {
		t.Fatalf("prompt missing on stderr: %q", stderr.String())
	}
	calls := srv.AssumeRoleCalls()
	if len(calls) != 1 || calls[0].TokenCode != "123456" || calls[0].SerialNumber != "arn:aws:iam::111122223333:mfa/example-user" || calls[0].DurationSeconds != "7200" {
		t.Fatalf("assume role calls %+v", calls)
	}
	if _, err := os.Stat(CredsCachePath(p, "role-mfa")); err != nil {
		t.Fatalf("credential cache not written: %v", err)
	}
	// Token cache removed: a new process must sign again but reuse the
	// cached credentials without prompting (non-interactive is fine).
	if err := os.Remove(TokenCachePath(p, req.Profile, req.EKSName, req.Region)); err != nil {
		t.Fatal(err)
	}
	iss2 := newIssuer(p, io.Discard)
	tok, err := iss2.Token(context.Background(), req)
	if err != nil || tok.FromCache {
		t.Fatalf("expected new token from cached credentials: %v", err)
	}
	if n := len(srv.AssumeRoleCalls()); n != 1 {
		t.Fatalf("AssumeRole called again: %d", n)
	}
	// Chained role through the MFA profile uses its own cache key.
	iss3 := newIssuer(p, io.Discard)
	_, err = iss3.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "role-of-role-mfa"})
	if !errors.Is(err, ErrMFARequired) {
		t.Fatalf("chained MFA profile without its own cache must need MFA: %v", err)
	}
	// Login-style forced credentials.
	iss4 := newIssuer(p, io.Discard)
	iss4.IsTerminal = func() bool { return true }
	iss4.Stdin = strings.NewReader("654321\n")
	c, res, err := iss4.Credentials(context.Background(), req, true)
	if err != nil || res.Kind != awsprof.KindAssumeRoleMFA || c.AccessKeyID != fakests.AccessKeyID {
		t.Fatalf("forced credentials: %v %+v", err, res)
	}
	if calls := srv.AssumeRoleCalls(); len(calls) != 2 || calls[1].TokenCode != "654321" {
		t.Fatalf("forced login did not re-assume: %+v", calls)
	}
	id, err := iss4.CallerIdentity(context.Background(), req)
	if err != nil || *id.Account != fakests.Account {
		t.Fatalf("caller identity: %v", err)
	}
}

func TestMFAPromptTimeout(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	var stderr bytes.Buffer
	p := &prompter{stdin: r, stderr: &stderr, interactive: func() bool { return true }, serial: "arn:x", timeout: 50 * time.Millisecond}
	if _, err := p.Token(); err == nil || !strings.Contains(err.Error(), "초과") {
		t.Fatalf("expected timeout, got %v", err)
	}
	p.stdin = strings.NewReader("\n")
	if _, err := p.Token(); err == nil || err.Error() != "MFA 코드가 비어 있습니다. 다시 실행하세요." {
		t.Fatalf("empty code must fail: %v", err)
	}
	stderr.Reset()
	p.stdin = strings.NewReader("")
	if _, err := p.Token(); err == nil || err.Error() != "MFA 코드를 읽을 수 없습니다: EOF" {
		t.Fatalf("EOF: %v", err)
	}
	if !strings.HasSuffix(stderr.String(), ": \n") {
		t.Fatalf("^D must end the prompt line: %q", stderr.String())
	}
	p.stdin = strings.NewReader(" 000111 \n")
	if code, err := p.Token(); err != nil || code != "000111" {
		t.Fatalf("code %q %v", code, err)
	}
}

func TestClearTargets(t *testing.T) {
	p := isolate(t)
	req := Request{EKSName: testEKSName, Region: testRegion, Profile: "static"}
	writeTokenCache(t, p, req, time.Now().Add(time.Hour), nil)
	other := Request{EKSName: "other", Region: testRegion, Profile: "x"}
	keep := writeTokenCache(t, p, other, time.Now().Add(time.Hour), nil)
	n, err := ClearTargets(p, []CacheTarget{{Profile: "static", EKSName: testEKSName, Region: testRegion}})
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("other cache removed")
	}
	if err := ClearAll(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.CacheDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cache dir not removed")
	}
}

// TestClearAllSymlinkedCacheDir: removing only the link would leave the
// tokens in its target, so ClearAll must fail and name the target.
func TestClearAllSymlinkedCacheDir(t *testing.T) {
	p := isolate(t)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	tok := filepath.Join(elsewhere, "eks", "x.json")
	if err := os.MkdirAll(filepath.Dir(tok), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tok, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, p.CacheDir()); err != nil {
		t.Skipf("symlink: %v", err)
	}
	err := ClearAll(p)
	real, _ := filepath.EvalSymlinks(elsewhere)
	if err == nil || !strings.Contains(err.Error(), "심볼릭 링크라 지우지 않았습니다") || !strings.Contains(err.Error(), real) {
		t.Fatalf("want symlink error naming %s, got %v", real, err)
	}
	if _, err := os.Stat(tok); err != nil {
		t.Fatal("target contents must not be touched")
	}
}

// TestClearSymlinkedCacheSubdir: a symlinked cache/eks (or aws/kube) is
// refused like cache/ itself; nothing is removed, so a failed clear never
// leaves some caches gone and the linked tokens in place.
func TestClearSymlinkedCacheSubdir(t *testing.T) {
	for _, sub := range []string{"eks", "aws", "kube"} {
		t.Run(sub, func(t *testing.T) {
			p := isolate(t)
			req := Request{EKSName: testEKSName, Region: testRegion, Profile: "static"}
			elsewhere := filepath.Join(t.TempDir(), "elsewhere")
			tok := filepath.Join(elsewhere, "x.json")
			if err := os.MkdirAll(elsewhere, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tok, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, d := range []string{p.EKSCacheDir(), p.AWSCacheDir(), p.KubeCacheDir()} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			var kept string
			if sub != "eks" {
				kept = writeTokenCache(t, p, req, time.Now().Add(time.Hour), nil)
			}
			link := filepath.Join(p.CacheDir(), sub)
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, link); err != nil {
				t.Skipf("symlink: %v", err)
			}
			real, _ := filepath.EvalSymlinks(elsewhere)
			want := "캐시 디렉터리가 심볼릭 링크라 지우지 않았습니다: " + link + " -> " + real
			if err := ClearAll(p); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("ClearAll: want %q, got %v", want, err)
			}
			n, err := ClearTargets(p, []CacheTarget{{Profile: "static", EKSName: testEKSName, Region: testRegion}})
			if n != 0 || err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("ClearTargets: n=%d err=%v", n, err)
			}
			if _, err := os.Stat(tok); err != nil {
				t.Fatal("link target contents must not be touched")
			}
			if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("link removed: %v", err)
			}
			if kept != "" {
				if _, err := os.Stat(kept); err != nil {
					t.Fatal("nothing may be removed when the clear is refused")
				}
			}
		})
	}
}
