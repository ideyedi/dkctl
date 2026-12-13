// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // the AWS SSO token cache key is sha1(start URL)
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/ideyedi/dkctl/internal/eksauth/fakests"
	"github.com/ideyedi/dkctl/internal/fsutil"
)

// stsErrorServer answers every STS call with the given query-protocol
// error.
func stsErrorServer(t *testing.T, status int, code, msg string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(status)
		fmt.Fprintf(w, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>00000000-0000-0000-0000-000000000003</RequestId></ErrorResponse>`, code, msg)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// assertPlain checks a user message carries no raw SDK chain.
func assertPlain(t *testing.T, err error) {
	t.Helper()
	for _, s := range []string{sdkCacheWrapper, "operation error", "https response error", "api error"} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("raw SDK text %q in %q", s, err.Error())
		}
	}
}

// withMFAInput makes i interactive with stdin as the typed input.
func withMFAInput(i *Issuer, stdin string) {
	i.IsTerminal = func() bool { return true }
	i.Stdin = strings.NewReader(stdin)
}

func TestClassifyCommonFailures(t *testing.T) {
	req := func(profile string) Request {
		return Request{EKSName: testEKSName, Region: testRegion, Profile: profile, Cluster: "prod"}
	}
	t.Run("wrong-mfa-code", func(t *testing.T) {
		p := isolate(t)
		srv := stsErrorServer(t, http.StatusForbidden, "AccessDenied", "MultiFactorAuthentication failed with invalid MFA one time pass code.")
		t.Setenv("AWS_ENDPOINT_URL_STS", srv.URL)
		iss := newIssuer(p, io.Discard)
		withMFAInput(iss, "123456\n")
		_, err := iss.Token(context.Background(), req("role-mfa"))
		if !errors.Is(err, ErrMFAInput) || err.Error() != "MFA 코드가 올바르지 않습니다. 다시 실행하세요." {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("empty-mfa-code", func(t *testing.T) {
		p := isolate(t)
		srv := fakests.New()
		defer srv.Close()
		t.Setenv("AWS_ENDPOINT_URL_STS", srv.URL)
		iss := newIssuer(p, io.Discard)
		withMFAInput(iss, "\n")
		_, err := iss.Token(context.Background(), req("role-mfa"))
		if !errors.Is(err, ErrMFAInput) || err.Error() != "MFA 코드가 비어 있습니다. 다시 실행하세요." {
			t.Fatalf("got %v", err)
		}
		if n := len(srv.AssumeRoleCalls()); n != 0 {
			t.Fatalf("AssumeRole called %d times", n)
		}
	})
	t.Run("expired-source-keys", func(t *testing.T) {
		p := isolate(t)
		srv := stsErrorServer(t, http.StatusForbidden, "ExpiredToken", "The security token included in the request is expired")
		t.Setenv("AWS_ENDPOINT_URL_STS", srv.URL)
		iss := newIssuer(p, io.Discard)
		withMFAInput(iss, "123456\n")
		_, err := iss.Token(context.Background(), req("role-mfa"))
		if !errors.Is(err, ErrCredentials) || !strings.HasPrefix(err.Error(), "source 프로필 static의 액세스 키가 만료되었거나 무효입니다.") {
			t.Fatalf("got %v", err)
		}
		assertPlain(t, err)
	})
	t.Run("invalid-static-keys", func(t *testing.T) {
		p := isolate(t)
		srv := stsErrorServer(t, http.StatusForbidden, "InvalidClientTokenId", "The security token included in the request is invalid.")
		t.Setenv("AWS_ENDPOINT_URL_STS", srv.URL)
		_, err := newIssuer(p, io.Discard).CallerIdentity(context.Background(), req("static"))
		if !errors.Is(err, ErrCredentials) || !strings.HasPrefix(err.Error(), "AWS 프로필 static의 액세스 키가 만료되었거나 무효입니다.") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("sts-unreachable", func(t *testing.T) {
		p := isolate(t)
		srv := httptest.NewServer(http.NotFoundHandler())
		host := strings.TrimPrefix(srv.URL, "http://")
		srv.Close()
		t.Setenv("AWS_ENDPOINT_URL_STS", "http://"+host)
		iss := newIssuer(p, io.Discard)
		iss.STSOptions = []STSOptionsFunc{func(o *sts.Options) {
			o.Retryer = retry.NewStandard(func(so *retry.StandardOptions) {
				so.MaxAttempts = 2
				so.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return 0, nil })
			})
		}}
		_, err := iss.CallerIdentity(context.Background(), req("static"))
		want := "STS(" + host + ")에 연결할 수 없습니다. 네트워크/VPN/AWS_ENDPOINT_URL_STS를 확인하세요."
		if !errors.Is(err, ErrCredentials) || err.Error() != want {
			t.Fatalf("got %v, want %q", err, want)
		}
		var me *retry.MaxAttemptsError
		if !errors.As(err, &me) {
			t.Fatalf("cause should be the retry error: %v", err)
		}
	})
	t.Run("no-credentials", func(t *testing.T) {
		p := isolate(t)
		_, err := newIssuer(p, io.Discard).Token(context.Background(), req("default"))
		f := fixtureFiles()
		want := "AWS 프로필 default에 자격증명이 없습니다. 'dkctl doctor'를 실행하거나 AWS 설정 파일을 확인하세요: " + f.Config + ", " + f.Credentials
		if !errors.Is(err, ErrCredentials) || err.Error() != want {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("no-credentials-imds-refused", func(t *testing.T) {
		// Where the instance-metadata endpoint refuses connections (VPN,
		// Docker, WSL), the fallback fails with a network error; it is
		// still a profile without credentials, not a network problem.
		p := isolate(t)
		srv := httptest.NewServer(http.NotFoundHandler())
		imds := srv.URL
		srv.Close()
		t.Setenv("AWS_EC2_METADATA_DISABLED", "false")
		t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", imds)
		_, err := newIssuer(p, io.Discard).Token(context.Background(), req("default"))
		f := fixtureFiles()
		want := "AWS 프로필 default에 자격증명이 없습니다. 'dkctl doctor'를 실행하거나 AWS 설정 파일을 확인하세요: " + f.Config + ", " + f.Credentials
		if !errors.Is(err, ErrCredentials) || err.Error() != want {
			t.Fatalf("got %v", err)
		}
	})
}

// writeSSOToken writes a valid-looking legacy SSO token cache entry for
// the fixture start URL into the isolated home.
func writeSSOToken(t *testing.T) {
	t.Helper()
	sum := sha1.Sum([]byte("https://example.awsapps.com/start")) //nolint:gosec // AWS cache key
	dir := filepath.Join(os.Getenv("HOME"), ".aws", "sso", "cache")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"startUrl":"https://example.awsapps.com/start","region":"us-east-1","accessToken":"EXAMPLEACCESSTOKEN","expiresAt":%q}`,
		time.Now().Add(8*time.Hour).UTC().Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(dir, hex.EncodeToString(sum[:])+".json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSSOPortalUnauthorized: a token the SSO portal rejects (401
// UnauthorizedException) is an expired SSO session, not a generic error.
func TestSSOPortalUnauthorized(t *testing.T) {
	p := isolate(t)
	writeSSOToken(t)
	portal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Amzn-Errortype", "UnauthorizedException")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message":"Session token not found or invalid"}`)
	}))
	defer portal.Close()
	t.Setenv("AWS_ENDPOINT_URL_SSO", portal.URL)
	_, err := newIssuer(p, io.Discard).Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "sso-legacy", Cluster: "prod", RW: true})
	if !errors.Is(err, ErrSSOExpired) || err.Error() != "SSO 세션이 만료되었습니다. 'dkctl login prod --rw' 또는 'aws sso login --profile sso-legacy'를 실행하세요." {
		t.Fatalf("got %v", err)
	}
}

// syncBuffer is a goroutine-safe bytes.Buffer.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestMFALockWaitNotice: a process that waits for another one's MFA input
// says so instead of hanging silently.
func TestMFALockWaitNotice(t *testing.T) {
	p := isolate(t)
	store := newCacheStore(p, io.Discard)
	lockPath := mfaLockPath(p, "role-mfa")
	held, err := fsutil.AcquireLock(lockPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	var stderr syncBuffer
	f := &fileCredsProvider{
		inner: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "ASIAIOSFODNN7EXAMPLE", SecretAccessKey: "x", SessionToken: "y", CanExpire: true, Expires: time.Now().Add(time.Hour)}, nil
		}),
		store: store, path: CredsCachePath(p, "role-mfa"), lockPath: lockPath, profile: "role-mfa", now: time.Now, stderr: &stderr,
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.Retrieve(context.Background())
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(stderr.String(), "다른 dkctl 프로세스의 MFA 입력을 기다리는 중... (최대 130초)") {
		if time.Now().After(deadline) {
			held.Unlock()
			t.Fatalf("no waiting notice: %q", stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	held.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestLoginFreshTokenAndSingleConfig: a forced token skips the token cache
// (dkctl login after re-authentication), and the token and the caller
// identity of one Issuer share one aws.Config, so credentials are fetched
// once.
func TestLoginFreshTokenAndSingleConfig(t *testing.T) {
	p := isolate(t)
	srv := fakests.New()
	defer srv.Close()
	t.Setenv("AWS_ENDPOINT_URL_STS", srv.URL)
	req := Request{EKSName: testEKSName, Region: testRegion, Profile: "static"}
	if _, err := newIssuer(p, io.Discard).Token(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	iss := newIssuer(p, io.Discard)
	loads := 0
	iss.LoadConfig = func(ctx context.Context, opts ...func(*config.LoadOptions) error) (aws.Config, error) {
		loads++
		return config.LoadDefaultConfig(ctx, opts...)
	}
	forced := req
	forced.Force = true
	tok, err := iss.Token(context.Background(), forced)
	if err != nil {
		t.Fatal(err)
	}
	if tok.FromCache {
		t.Fatal("forced token must not come from the cache")
	}
	if _, err := iss.CallerIdentity(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if loads != 1 {
		t.Fatalf("config loaded %d times, want 1", loads)
	}
	// The forced token was written to the cache.
	again, err := newIssuer(p, io.Discard).Token(context.Background(), req)
	if err != nil || !again.FromCache || again.Value != tok.Value {
		t.Fatalf("forced token not cached: %v", err)
	}
}
