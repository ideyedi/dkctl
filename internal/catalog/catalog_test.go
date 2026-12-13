// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package catalog

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

// testCA returns a base64-encoded self-signed PEM certificate.
func testCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "kubernetes"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func validYAML(t *testing.T) string {
	return `apiVersion: dkctl/v1
kind: ClusterCatalog
clusters:
  - name: alpha
    description: "test"
    eksName: alpha-eks
    region: ap-northeast-2
    accountId: "123456789012"
    endpoint: https://ABCDEF.gr7.ap-northeast-2.eks.amazonaws.com
    certificateAuthorityData: ` + testCA(t) + `
    defaultNamespace: apps
    labels:
      env: dev
    access:
      ro:
        awsProfile: alpha-ro
      rw:
        awsProfile: alpha-rw
  - name: beta
    eksName: beta
    region: cn-north-1
    accountId: "123456789012"
    endpoint: https://XYZ.yl4.cn-north-1.eks.amazonaws.com.cn:443
    certificateAuthorityData: ` + testCA(t) + `
    access:
      ro:
        awsProfile: beta-ro
`
}

func mustParse(t *testing.T, s string) *ClusterCatalog {
	t.Helper()
	cc, err := ParseCatalog([]byte(s))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return cc
}

func TestValidCatalog(t *testing.T) {
	cc := mustParse(t, validYAML(t))
	if err := cc.ValidateWith(ValidateOptions{}); err != nil {
		t.Fatalf("validate: %v", err)
	}
	a := cc.Find("alpha")
	if a == nil || !a.HasRW() || a.Profile(RW) != "alpha-rw" || a.Namespace() != "apps" {
		t.Fatalf("alpha: %+v", a)
	}
	b := cc.Find("beta")
	if b.HasRW() || b.Namespace() != DefaultNamespace || b.Profile(RW) != "" {
		t.Fatalf("beta: %+v", b)
	}
	if got := strings.Join(cc.Names(), ","); got != "alpha,beta" {
		t.Fatalf("names %s", got)
	}
	if cc.Find("nope") != nil {
		t.Fatal("found missing")
	}
	pemBytes, err := a.CADataPEM()
	if err != nil || !strings.Contains(string(pemBytes), "BEGIN CERTIFICATE") {
		t.Fatalf("ca pem: %v", err)
	}
}

func TestUnknownFieldRejected(t *testing.T) {
	s := strings.Replace(validYAML(t), "    description: \"test\"\n", "    description: \"test\"\n    bogus: 1\n", 1)
	if _, err := ParseCatalog([]byte(s)); err == nil {
		t.Fatal("expected unknown field error")
	}
	var ve *ValidationError
	_, err := ParseCatalog([]byte("clusters: [\n"))
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
}

func problemsOf(t *testing.T, err error) string {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected *ValidationError, got %v", err)
	}
	return strings.Join(ve.Problems, "\n")
}

func TestValidationCases(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(c *Cluster)
		want   string
	}{
		{"bad name", func(c *Cluster) { c.Name = "Alpha" }, "name은"},
		{"long name", func(c *Cluster) { c.Name = strings.Repeat("a", 42) }, "name은"},
		{"ro suffix", func(c *Cluster) { c.Name = "alpha-ro" }, "-ro, -rw"},
		{"rw suffix", func(c *Cluster) { c.Name = "alpha-rw" }, "-ro, -rw"},
		{"http scheme", func(c *Cluster) { c.Endpoint = "http://ABC.gr7.ap-northeast-2.eks.amazonaws.com" }, "https://"},
		{"bad host", func(c *Cluster) { c.Endpoint = "https://evil.example.com" }, "허용 목록"},
		{"suffix trick", func(c *Cluster) { c.Endpoint = "https://eks.amazonaws.com.evil.com" }, "허용 목록"},
		{"bare suffix", func(c *Cluster) { c.Endpoint = "https://.eks.amazonaws.com" }, ""},
		{"bad port", func(c *Cluster) { c.Endpoint = "https://ABC.gr7.ap-northeast-2.eks.amazonaws.com:8443" }, "허용 목록"},
		{"userinfo", func(c *Cluster) { c.Endpoint = "https://u:p@ABC.gr7.ap-northeast-2.eks.amazonaws.com" }, "호스트와 포트만"},
		{"path", func(c *Cluster) { c.Endpoint = "https://ABC.gr7.ap-northeast-2.eks.amazonaws.com/x" }, "호스트와 포트만"},
		{"empty endpoint", func(c *Cluster) { c.Endpoint = "" }, "endpoint는 필수"},
		{"bad CA base64", func(c *Cluster) { c.CertificateAuthorityData = "!!!" }, "base64"},
		{"CA not PEM", func(c *Cluster) { c.CertificateAuthorityData = base64.StdEncoding.EncodeToString([]byte("hello")) }, "PEM 인증서가 아닙니다"},
		{"CA bad cert", func(c *Cluster) {
			c.CertificateAuthorityData = base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("junk")}))
		}, "해석할 수 없습니다"},
		{"CA wrong block", func(c *Cluster) {
			c.CertificateAuthorityData = base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("junk")}))
		}, "인증서가 아닙니다"},
		{"account short", func(c *Cluster) { c.AccountID = "12345" }, "accountId"},
		{"account alpha", func(c *Cluster) { c.AccountID = "12345678901a" }, "accountId"},
		{"missing ro", func(c *Cluster) { c.Access.RO = nil }, "access.ro.awsProfile은 필수"},
		{"empty ro", func(c *Cluster) { c.Access.RO.AWSProfile = "" }, "access.ro.awsProfile은 필수"},
		{"ro equals rw", func(c *Cluster) { c.Access.RW.AWSProfile = c.Access.RO.AWSProfile }, "같습니다"},
		{"empty rw", func(c *Cluster) { c.Access.RW.AWSProfile = "" }, "access.rw.awsProfile이 비어"},
		{"bad region", func(c *Cluster) { c.Region = "seoul" }, "region"},
		{"missing eksName", func(c *Cluster) { c.EKSName = "" }, "eksName"},
		{"eksName with space", func(c *Cluster) { c.EKSName = "a b" }, "eksName"},
		{"bad namespace", func(c *Cluster) { c.DefaultNamespace = "Bad_NS" }, "defaultNamespace"},
		{"profile with dash first", func(c *Cluster) { c.Access.RO.AWSProfile = "-x" }, "형식"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cc := mustParse(t, validYAML(t))
			tc.mutate(&cc.Clusters[0])
			err := cc.ValidateWith(ValidateOptions{})
			if err == nil {
				t.Fatal("expected error")
			}
			if tc.want != "" && !strings.Contains(problemsOf(t, err), tc.want) {
				t.Fatalf("problems %q do not contain %q", problemsOf(t, err), tc.want)
			}
		})
	}
}

func TestDuplicateNameAndAggregation(t *testing.T) {
	cc := mustParse(t, validYAML(t))
	cc.Clusters[1].Name = "alpha"
	cc.Clusters[1].AccountID = "x"
	err := cc.ValidateWith(ValidateOptions{})
	p := problemsOf(t, err)
	if !strings.Contains(p, "중복") || !strings.Contains(p, "accountId") {
		t.Fatalf("problems: %s", p)
	}
	if !strings.HasPrefix(err.Error(), "clusters.yaml: ") {
		t.Fatalf("error prefix: %s", err)
	}
}

func TestHeaderValidation(t *testing.T) {
	cc := mustParse(t, validYAML(t))
	cc.APIVersion = "v1"
	cc.Kind = "Other"
	p := problemsOf(t, cc.ValidateWith(ValidateOptions{}))
	if !strings.Contains(p, "apiVersion") || !strings.Contains(p, "kind") {
		t.Fatal(p)
	}
}

func TestExtraEndpointHosts(t *testing.T) {
	t.Setenv(EnvExtraEndpointHosts, "")
	if ExtraEndpointHostsSet() {
		t.Fatal("should be unset")
	}
	cc := mustParse(t, validYAML(t))
	cc.Clusters[0].Endpoint = "https://127.0.0.1:6443"
	if err := cc.Validate(); err == nil {
		t.Fatal("127.0.0.1 must be rejected without extra hosts")
	}
	t.Setenv(EnvExtraEndpointHosts, " 127.0.0.1 , kind.local ")
	if !ExtraEndpointHostsSet() {
		t.Fatal("should be set")
	}
	if got := ExtraEndpointHosts(); len(got) != 2 || got[0] != "127.0.0.1" || got[1] != "kind.local" {
		t.Fatalf("hosts %v", got)
	}
	if !strings.Contains(ExtraEndpointHostsWarning(), "127.0.0.1") {
		t.Fatal(ExtraEndpointHostsWarning())
	}
	if err := cc.Validate(); err != nil {
		t.Fatalf("extra host with any port must pass: %v", err)
	}
	// extra hosts are exact: a different host is still rejected
	cc.Clusters[0].Endpoint = "https://127.0.0.2:6443"
	if err := cc.Validate(); err == nil {
		t.Fatal("non-listed host accepted")
	}
}

func TestEndpointAllowed(t *testing.T) {
	cases := []struct {
		host, port string
		want       bool
	}{
		{"abc.gr7.us-east-1.eks.amazonaws.com", "", true},
		{"ABC.gr7.us-east-1.EKS.amazonaws.com", "443", true},
		{"abc.eks.amazonaws.com.cn", "", true},
		{"abc.eks.amazonaws.com", "444", false},
		{"eks.amazonaws.com", "", false},
		{"abceks.amazonaws.com", "", false},
		{"abc.eks.amazonaws.com.evil", "", false},
	}
	for _, c := range cases {
		if got := EndpointAllowed(c.host, c.port, nil); got != c.want {
			t.Errorf("EndpointAllowed(%q,%q)=%v", c.host, c.port, got)
		}
	}
}

func TestNumericAccountIDHint(t *testing.T) {
	cc, err := ParseCatalog([]byte("apiVersion: dkctl/v1\nkind: ClusterCatalog\nclusters:\n  - name: a\n    accountId: 011122223333\n  - name: b\n    accountId: \"12\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = cc.ValidateWith(ValidateOptions{})
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("got %v", err)
	}
	var a, b string
	for _, p := range ve.Problems {
		switch {
		case strings.HasPrefix(p, "clusters[0](a): accountId"):
			a = p
		case strings.HasPrefix(p, "clusters[1](b): accountId"):
			b = p
		}
	}
	if !strings.Contains(a, "따옴표로 감싸세요") || b == "" || strings.Contains(b, "따옴표") {
		t.Errorf("a=%q b=%q", a, b)
	}
}

// TestMessagesNoParticleAfterValue checks that no Korean particle follows
// a variable value (its form depends on the value: "clusters[1]와").
func TestMessagesNoParticleAfterValue(t *testing.T) {
	cc := mustParse(t, validYAML(t))
	cc.Clusters[1].Name = "alpha"
	cc.Clusters[0].Endpoint = "https://evil.example.com"
	p := problemsOf(t, cc.ValidateWith(ValidateOptions{}))
	for _, want := range []string{
		"clusters[1](alpha): name이 중복됩니다(같은 name: clusters[0])",
		`clusters[0](alpha): endpoint가 허용 목록(*.eks.amazonaws.com, *.eks.amazonaws.com.cn, 포트 443)에 없습니다: 호스트 "evil.example.com", 포트 443(기본값)`,
	} {
		if !strings.Contains(p, want) {
			t.Errorf("problems lack %s: %s", want, p)
		}
	}
	cc.Clusters[0].Endpoint = "https://x.eks.amazonaws.com:8443"
	if p := problemsOf(t, cc.ValidateWith(ValidateOptions{})); !strings.Contains(p, `호스트 "x.eks.amazonaws.com", 포트 8443`) {
		t.Errorf("port: %s", p)
	}
}
