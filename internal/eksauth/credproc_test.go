// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/credentials/processcreds"

	"github.com/ideyedi/dkctl/internal/awsprof"
)

const (
	procSecret  = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYPROCSECRET"
	procSession = "FwoGZXIvYXdzEProcSessionTokenValue"
)

// procOutput is credential_process output that fails to parse (Expiration
// is not RFC3339) and therefore ends up verbatim in the SDK error.
var procOutput = fmt.Sprintf(`{"Version":1,"AccessKeyId":"ASIAPROCEXAMPLE","SecretAccessKey":%q,"SessionToken":%q,"Expiration":"2026-12-12 10:00:00"}`, procSecret, procSession)

func assertNoProcSecret(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("want error")
	}
	if !errors.Is(err, ErrCredentials) {
		t.Fatalf("want ErrCredentials, got %v", err)
	}
	// Every text reachable from the error, including the cause chain.
	texts := []string{err.Error(), fmt.Sprintf("%+v", err)}
	for e := errors.Unwrap(err); e != nil; e = errors.Unwrap(e) {
		texts = append(texts, e.Error())
	}
	var ue *UserError
	if errors.As(err, &ue) && ue.Err != nil {
		texts = append(texts, ue.Err.Error())
	}
	for _, s := range texts {
		for _, secret := range []string{procSecret, procSession, "SecretAccessKey", "SessionToken"} {
			if strings.Contains(s, secret) {
				t.Fatalf("error text leaks %q: %s", secret, s)
			}
		}
	}
	if !strings.Contains(err.Error(), "credential_process") {
		t.Fatalf("message should name credential_process: %s", err.Error())
	}
}

func TestClassifyCredentialProcessParseError(t *testing.T) {
	sdkErr := &processcreds.ProviderError{Err: fmt.Errorf("parse failed of process output: %s, error: %w", procOutput, errors.New("bad time"))}
	wrapped := fmt.Errorf("failed to refresh cached credentials, %w", sdkErr)
	iss := &Issuer{}
	err := iss.classify(wrapped, Request{Profile: "proc"}, &awsprof.Resolution{Kind: awsprof.KindOther})
	assertNoProcSecret(t, err)
	if !strings.Contains(err.Error(), "프로필 proc") {
		t.Fatalf("message %q", err.Error())
	}
}

func TestClassifyUnwrappedProcessOutputIsScrubbed(t *testing.T) {
	// A wrapper that formats with %v loses the ProviderError type.
	err := (&Issuer{}).classify(errors.New("resolve: parse failed of process output: "+procOutput), Request{Profile: "proc"}, nil)
	assertNoProcSecret(t, err)
}

func TestClassifyCredentialProcessExitCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	p := isolate(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config")
	if err := os.WriteFile(cfg, []byte("[profile proc]\ncredential_process = sh -c 'echo "+procSecret+"; exit 3'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	iss := newIssuer(p, io.Discard)
	iss.AWSFiles = &awsprof.Files{Config: cfg, Credentials: filepath.Join(dir, "credentials")}
	_, err := iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "proc"})
	assertNoProcSecret(t, err)
	if !strings.Contains(err.Error(), "종료 코드 3") {
		t.Fatalf("message %q", err.Error())
	}
}

func TestCredentialProcessUnparsableOutputEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	p := isolate(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "helper.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat <<'EOF'\n"+procOutput+"\nEOF\n"), 0o700); err != nil { //nolint:gosec // test helper must be executable
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config")
	if err := os.WriteFile(cfg, []byte("[profile proc]\ncredential_process = "+script+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	iss := newIssuer(p, io.Discard)
	iss.AWSFiles = &awsprof.Files{Config: cfg, Credentials: filepath.Join(dir, "credentials")}
	_, err := iss.Token(context.Background(), Request{EKSName: testEKSName, Region: testRegion, Profile: "proc"})
	assertNoProcSecret(t, err)
	if !strings.Contains(err.Error(), "출력을 해석하지 못했거나") {
		t.Fatalf("message %q", err.Error())
	}
}
