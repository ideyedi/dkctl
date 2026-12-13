// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/internal/awsprof"
	"github.com/ideyedi/dkctl/internal/logx"
)

//nolint:gosec // fake values in the AWS documentation style
const (
	leakSessionToken = "IQoJb3JpZ2luX2VjEXAMPLEleakTestTmpCredValue0123456789abcdefXYZ=="
	leakSecretKey    = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLELEAKKEY"
)

func TestRedactSecrets(t *testing.T) {
	cases := []struct{ in, want string }{
		{"x-amz-security-token:" + leakSessionToken + "\nhost:sts", "x-amz-security-token:***\nhost:sts"},
		{"X-Amz-Security-Token=abc%2Fdef&X-Amz-Signature=0123abcd&X-Amz-Credential=AKIAIOSFODNN7EXAMPLE%2F20261212%2Fus-east-1",
			"X-Amz-Security-Token=***&X-Amz-Signature=***&X-Amz-Credential=***"},
		{"Credential=AKIAIOSFODNN7EXAMPLE/20261212/us-east-1/sts/aws4_request, Signature=0123456789abcdef0123456789abcdef",
			"Credential=AKIA************MPLE/20261212/us-east-1/sts/aws4_request, Signature=***"},
		{"aws_secret_access_key = " + leakSecretKey, "aws_secret_access_key = ***"},
		{`"SessionToken":"` + leakSessionToken + `"`, `"SessionToken":"***"`},
		{"token " + leakSessionToken + " end", "token *** end"},
		{"secret " + leakSecretKey, "secret ***"},
		// Not secrets: paths, ARNs, request ids, hex digests, words.
		{"open /Users/someone/Workspaces/project/internal/config: denied", "open /Users/someone/Workspaces/project/internal/config: denied"},
		{"arn:aws:sts::111122223333:assumed-role/ReadOnlyAccessRole/session", "arn:aws:sts::111122223333:assumed-role/ReadOnlyAccessRole/session"},
		{"RequestID: 00000000-0000-0000-0000-000000000003", "RequestID: 00000000-0000-0000-0000-000000000003"},
		{"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"open %2FUsers%2Fsomeone%2FWorkspaces%2Fproject%2Finternal%2Fconfig failed", "open %2FUsers%2Fsomeone%2FWorkspaces%2Fproject%2Finternal%2Fconfig failed"},
		// URL-encoded secrets without their key names.
		{"token was " + url.QueryEscape(leakSessionToken) + " end", "token was *** end"},
		{"secret " + url.QueryEscape(leakSecretKey), "secret ***"},
	}
	for _, c := range cases {
		if got := RedactSecrets(c.in); got != c.want {
			t.Errorf("RedactSecrets(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

// A random 400-character session token, URL-encoded and quoted without
// its key name (an endpoint echoing a query string), is scrubbed whole:
// %2B, %2F and %3D split it into pieces that the plain base64 match alone
// would leave.
func TestRedactSecretsURLEncodedToken(t *testing.T) {
	raw := make([]byte, 300)
	for i := range 20 {
		if _, err := rand.Read(raw); err != nil {
			t.Fatal(err)
		}
		token := base64.StdEncoding.EncodeToString(raw)
		if len(token) != 400 {
			t.Fatalf("token length %d", len(token))
		}
		upper := url.QueryEscape(token)
		lower := strings.NewReplacer("%2B", "%2b", "%2F", "%2f", "%3D", "%3d").Replace(upper)
		for _, enc := range []string{upper, lower} {
			got := RedactSecrets("token was " + enc + " (request 1)")
			if got != "token was *** (request 1)" {
				t.Fatalf("round %d: got %q", i, got)
			}
		}
		// Not one piece of 8 or more characters may survive in any form.
		got := RedactSecrets("X " + url.QueryEscape(token) + "&next=1")
		for _, piece := range strings.FieldsFunc(token, func(r rune) bool { return r == '+' || r == '/' || r == '=' }) {
			if len(piece) >= 8 && strings.Contains(got, piece) {
				t.Fatalf("round %d: piece %q left in %q", i, piece, got)
			}
		}
	}
}

// echoSTS answers every STS call with 403 SignatureDoesNotMatch whose
// message quotes the signed request material, as some endpoints (proxies,
// emulators) do.
func echoSTS(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(http.StatusForbidden)
		msg := fmt.Sprintf("The request signature we calculated does not match. Canonical request: POST / x-amz-security-token:%s Authorization: %s",
			r.Header.Get("X-Amz-Security-Token"), r.Header.Get("Authorization"))
		fmt.Fprintf(w, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>SignatureDoesNotMatch</Code><Message>%s</Message></Error><RequestId>00000000-0000-0000-0000-000000000004</RequestId></ErrorResponse>`, msg)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A service error message can quote the session token. Neither the user
// error nor the debug log may contain it: the user sees the operation,
// the error code and the HTTP status (12.4).
func TestServiceErrorMessageIsNotEchoed(t *testing.T) {
	p := isolate(t)
	dir := t.TempDir()
	files := &awsprof.Files{Config: filepath.Join(dir, "config"), Credentials: filepath.Join(dir, "credentials")}
	writeTestFile(t, files.Config, "[profile temp]\nregion = us-east-1\n")
	writeTestFile(t, files.Credentials, "[temp]\naws_access_key_id = ASIAIOSFODNN7EXAMPLE\naws_secret_access_key = "+leakSecretKey+"\naws_session_token = "+leakSessionToken+"\n")
	t.Setenv("AWS_CONFIG_FILE", files.Config)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", files.Credentials)
	t.Setenv("AWS_ENDPOINT_URL_STS", echoSTS(t).URL)

	var log bytes.Buffer
	logx.SetOutput(&log)
	t.Cleanup(func() { logx.SetOutput(os.Stderr) })
	if err := logx.SetLevel("debug"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logx.SetLevel("warn") })

	iss := newIssuer(p, io.Discard)
	iss.AWSFiles = files
	_, err := iss.CallerIdentity(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "temp"})
	want := "AWS 자격증명을 가져오지 못했습니다(프로필 temp): STS GetCallerIdentity: SignatureDoesNotMatch (HTTP 403). 자세한 내용은 --log-level debug로 다시 실행해 확인하세요."
	if !errors.Is(err, ErrCredentials) || err.Error() != want {
		t.Fatalf("got %v\nwant %s", err, want)
	}
	if !strings.Contains(log.String(), "aws credentials error") {
		t.Fatalf("debug log lacks the error:\n%s", log.String())
	}
	for where, text := range map[string]string{"error": err.Error(), "debug log": log.String()} {
		for name, s := range map[string]string{"session token": leakSessionToken, "secret key": leakSecretKey, "access key id": "ASIAIOSFODNN7EXAMPLE"} {
			if strings.Contains(text, s) {
				t.Errorf("%s leaked to the %s:\n%s", name, where, text)
			}
		}
	}
}

// `dkctl login` without a terminal must not tell the user to run `dkctl
// login` again.
func TestLoginMFANonInteractiveHint(t *testing.T) {
	p := isolate(t)
	iss := newIssuer(p, io.Discard)
	req := Request{EKSName: testEKSName, Region: testRegion, Profile: "role-mfa", Cluster: "prod", RW: true, Login: true}
	_, _, err := iss.Credentials(context.Background(), req, true)
	if !errors.Is(err, ErrMFARequired) || err.Error() != "MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 터미널(TTY)에서 직접 실행하세요." {
		t.Fatalf("got %v", err)
	}
	t.Setenv(EnvNonInteractive, "1")
	_, _, err = iss.Credentials(context.Background(), req, true)
	if !errors.Is(err, ErrMFARequired) || !strings.Contains(err.Error(), "(DKCTL_NONINTERACTIVE=1). 이 변수를 해제하고") || strings.Contains(err.Error(), "dkctl login") {
		t.Fatalf("DKCTL_NONINTERACTIVE: got %v", err)
	}
}

// Without --dkctl-cluster, ClusterHint fills the spec's <cluster>
// placeholder; it is consulted only for the error message.
func TestClusterHintFillsLoginHint(t *testing.T) {
	p := isolate(t)
	iss := newIssuer(p, io.Discard)
	calls := 0
	iss.ClusterHint = func(r Request) (string, bool, bool) {
		calls++
		if r.Profile == "role-mfa" && r.EKSName == testEKSName && r.Region == testRegion {
			return "prod", true, true
		}
		return "", false, false
	}
	_, err := iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "role-mfa"})
	if !errors.Is(err, ErrMFARequired) || err.Error() != "MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 먼저 'dkctl login prod --rw'를 실행하세요." {
		t.Fatalf("got %v", err)
	}
	if calls != 1 {
		t.Fatalf("ClusterHint calls %d", calls)
	}
	// A static profile issues a token without consulting it.
	if _, err := iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "static"}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("ClusterHint called on the token path (%d)", calls)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
