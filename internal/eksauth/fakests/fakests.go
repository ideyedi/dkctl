// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package fakests is an in-memory STS endpoint for tests (AssumeRole and
// GetCallerIdentity, query protocol). Point AWS_ENDPOINT_URL_STS at URL.
// It never talks to AWS.
package fakests

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"
)

// Fake credentials returned by AssumeRole (AWS documentation style values).
//
//nolint:gosec // documentation example values, not secrets
const (
	AccessKeyID     = "ASIAIOSFODNN7EXAMPLE"
	SecretAccessKey = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYzEXAMPLESTSKEY"
	SessionToken    = "FwoGZXIvYXdzEXAMPLEfakeSessionTokenForDkctlTestsOnly"
	Account         = "111122223333"
)

// AssumeRoleCall records one AssumeRole request.
type AssumeRoleCall struct {
	RoleArn         string
	SerialNumber    string
	TokenCode       string
	DurationSeconds string
}

// Server is a fake STS.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	calls    []AssumeRoleCall
	identity int
	// Lifetime is the validity of issued credentials (default 1h).
	Lifetime time.Duration
}

// New starts a fake STS server. Close it with Close.
func New() *Server {
	s := &Server{Lifetime: time.Hour}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

// AssumeRoleCalls returns the AssumeRole requests seen so far.
func (s *Server) AssumeRoleCalls() []AssumeRoleCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]AssumeRoleCall(nil), s.calls...)
}

// IdentityCalls returns the number of GetCallerIdentity requests.
func (s *Server) IdentityCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.identity
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	switch r.Form.Get("Action") {
	case "AssumeRole":
		s.mu.Lock()
		s.calls = append(s.calls, AssumeRoleCall{
			RoleArn:         r.Form.Get("RoleArn"),
			SerialNumber:    r.Form.Get("SerialNumber"),
			TokenCode:       r.Form.Get("TokenCode"),
			DurationSeconds: r.Form.Get("DurationSeconds"),
		})
		life := s.Lifetime
		s.mu.Unlock()
		exp := time.Now().Add(life).UTC().Format(time.RFC3339)
		fmt.Fprintf(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
  <AssumeRoleResult>
    <Credentials>
      <AccessKeyId>%s</AccessKeyId>
      <SecretAccessKey>%s</SecretAccessKey>
      <SessionToken>%s</SessionToken>
      <Expiration>%s</Expiration>
    </Credentials>
    <AssumedRoleUser>
      <Arn>arn:aws:sts::%s:assumed-role/test/dkctl</Arn>
      <AssumedRoleId>AROAEXAMPLEROLEID:dkctl</AssumedRoleId>
    </AssumedRoleUser>
  </AssumeRoleResult>
  <ResponseMetadata><RequestId>00000000-0000-0000-0000-000000000001</RequestId></ResponseMetadata>
</AssumeRoleResponse>`, AccessKeyID, SecretAccessKey, SessionToken, exp, Account)
	case "GetCallerIdentity":
		s.mu.Lock()
		s.identity++
		s.mu.Unlock()
		fmt.Fprintf(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
  <GetCallerIdentityResult>
    <Arn>arn:aws:sts::%s:assumed-role/test/dkctl</Arn>
    <UserId>AROAEXAMPLEROLEID:dkctl</UserId>
    <Account>%s</Account>
  </GetCallerIdentityResult>
  <ResponseMetadata><RequestId>00000000-0000-0000-0000-000000000002</RequestId></ResponseMetadata>
</GetCallerIdentityResponse>`, Account, Account)
	default:
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `<ErrorResponse><Error><Type>Sender</Type><Code>InvalidAction</Code><Message>unsupported</Message></Error></ErrorResponse>`)
	}
}
