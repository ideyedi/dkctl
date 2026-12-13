// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package catalog defines the standard repository schema: the cluster
// catalog (clusters.yaml) and the standard metadata (dkctl.yaml), with
// strict parsing and validation.
package catalog

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	"sigs.k8s.io/yaml"
)

// APIVersion is the apiVersion of every dkctl schema document.
const APIVersion = "dkctl/v1"

// KindClusterCatalog is the kind of clusters.yaml.
const KindClusterCatalog = "ClusterCatalog"

// EnvExtraEndpointHosts lists extra exact endpoint hosts (comma separated,
// any port) allowed for tests and kind e2e.
const EnvExtraEndpointHosts = "DKCTL_EXTRA_ENDPOINT_HOSTS"

// DefaultNamespace is used when a cluster does not set defaultNamespace.
const DefaultNamespace = "default"

// Mode selects the read-only or read-write access of a cluster.
type Mode string

// Access modes.
const (
	RO Mode = "ro"
	RW Mode = "rw"
)

// ClusterCatalog is clusters.yaml.
type ClusterCatalog struct {
	APIVersion string    `json:"apiVersion"`
	Kind       string    `json:"kind"`
	Clusters   []Cluster `json:"clusters"`

	// numericAccountID marks clusters (by index) whose accountId was
	// written as a YAML number instead of a quoted string: leading zeros
	// are lost, so validation adds a hint to quote it.
	numericAccountID map[int]bool
}

// Cluster is one catalog entry.
type Cluster struct {
	Name                     string            `json:"name"`
	Description              string            `json:"description,omitempty"`
	EKSName                  string            `json:"eksName"`
	Region                   string            `json:"region"`
	AccountID                string            `json:"accountId"`
	Endpoint                 string            `json:"endpoint"`
	CertificateAuthorityData string            `json:"certificateAuthorityData"`
	DefaultNamespace         string            `json:"defaultNamespace,omitempty"`
	Labels                   map[string]string `json:"labels,omitempty"`
	Access                   Access            `json:"access"`
}

// Access maps access modes to AWS profiles.
type Access struct {
	RO *ProfileRef `json:"ro,omitempty"`
	RW *ProfileRef `json:"rw,omitempty"`
}

// ProfileRef names an AWS profile.
type ProfileRef struct {
	AWSProfile string `json:"awsProfile"`
}

// ResolvedProfiles are the AWS profiles actually used for a cluster after
// user overrides. RW is empty when the cluster has no rw access.
type ResolvedProfiles struct {
	RO string
	RW string
}

// Namespace returns the default namespace of the cluster.
func (c Cluster) Namespace() string {
	if c.DefaultNamespace == "" {
		return DefaultNamespace
	}
	return c.DefaultNamespace
}

// HasRW reports whether the catalog defines rw access for the cluster.
func (c Cluster) HasRW() bool { return c.Access.RW != nil }

// Profile returns the catalog default AWS profile for mode ("" if absent).
func (c Cluster) Profile(m Mode) string {
	switch m {
	case RO:
		if c.Access.RO != nil {
			return c.Access.RO.AWSProfile
		}
	case RW:
		if c.Access.RW != nil {
			return c.Access.RW.AWSProfile
		}
	}
	return ""
}

// CADataPEM returns the decoded certificate authority PEM bytes.
func (c Cluster) CADataPEM() ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.TrimSpace(c.CertificateAuthorityData))
}

// Find returns the cluster named name, or nil.
func (cc *ClusterCatalog) Find(name string) *Cluster {
	if cc == nil {
		return nil
	}
	for i := range cc.Clusters {
		if cc.Clusters[i].Name == name {
			return &cc.Clusters[i]
		}
	}
	return nil
}

// Names returns the cluster names in catalog order.
func (cc *ClusterCatalog) Names() []string {
	if cc == nil {
		return nil
	}
	out := make([]string, 0, len(cc.Clusters))
	for _, c := range cc.Clusters {
		out = append(out, c.Name)
	}
	return out
}

// ValidationError aggregates every validation problem.
type ValidationError struct {
	// File is the document being validated (e.g. "clusters.yaml").
	File     string
	Problems []string
}

func (e *ValidationError) Error() string {
	prefix := ""
	if e.File != "" {
		prefix = e.File + ": "
	}
	return prefix + strings.Join(e.Problems, "; ")
}

func (e *ValidationError) add(format string, a ...any) {
	e.Problems = append(e.Problems, fmt.Sprintf(format, a...))
}

// parseError is the error of file whose YAML yaml.UnmarshalStrict
// rejected with err: one "YAML 파싱 실패" problem listing what checkShape
// finds in data for the type of v (line and path of each value), or the
// decoder message when it finds nothing. checkShape never decides
// acceptance; it only explains a rejection.
func parseError(file string, data []byte, v any, err error) *ValidationError {
	text := YAMLErrorText(err)
	if probs := checkShape(data, v); len(probs) > 0 {
		text = strings.Join(probs, "; ")
	}
	return &ValidationError{File: file, Problems: []string{"YAML 파싱 실패: " + text}}
}

func (e *ValidationError) orNil() error {
	if len(e.Problems) == 0 {
		return nil
	}
	return e
}

// ParseCatalog strictly parses clusters.yaml (unknown fields are errors).
func ParseCatalog(data []byte) (*ClusterCatalog, error) {
	var cc ClusterCatalog
	if err := yaml.UnmarshalStrict(data, &cc); err != nil {
		return nil, parseError("clusters.yaml", data, &cc, err)
	}
	var raw struct {
		Clusters []struct {
			AccountID any `json:"accountId"`
		} `json:"clusters"`
	}
	if yaml.Unmarshal(data, &raw) == nil {
		for i, c := range raw.Clusters {
			if _, ok := c.AccountID.(float64); ok {
				if cc.numericAccountID == nil {
					cc.numericAccountID = map[int]bool{}
				}
				cc.numericAccountID[i] = true
			}
		}
	}
	return &cc, nil
}

// ValidateOptions configures catalog validation.
type ValidateOptions struct {
	// ExtraHosts are exact endpoint hosts allowed in addition to the EKS
	// allow-list (any port).
	ExtraHosts []string
}

// ExtraEndpointHosts returns the hosts listed in DKCTL_EXTRA_ENDPOINT_HOSTS.
func ExtraEndpointHosts() []string {
	var out []string
	for _, h := range strings.Split(os.Getenv(EnvExtraEndpointHosts), ",") {
		if h = strings.TrimSpace(h); h != "" {
			out = append(out, strings.ToLower(h))
		}
	}
	return out
}

// ExtraEndpointHostsSet reports whether DKCTL_EXTRA_ENDPOINT_HOSTS is set to
// a non-empty host list (callers print ExtraEndpointHostsWarning).
func ExtraEndpointHostsSet() bool { return len(ExtraEndpointHosts()) > 0 }

// ExtraEndpointHostsWarning is printed by sync/apply/doctor when the extra
// endpoint hosts variable is in effect.
func ExtraEndpointHostsWarning() string {
	return fmt.Sprintf("경고: 환경 변수 %s 설정에 따라 다음 엔드포인트 호스트를 추가로 허용합니다: %s",
		EnvExtraEndpointHosts, strings.Join(ExtraEndpointHosts(), ","))
}

var (
	nameRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	eksNameRE = regexp.MustCompile(`^[0-9A-Za-z][A-Za-z0-9_-]{0,99}$`)
	regionRE  = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)
	accountRE = regexp.MustCompile(`^[0-9]{12}$`)
	profileRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@+=,/-]*$`)
)

// Validate validates the catalog using DKCTL_EXTRA_ENDPOINT_HOSTS.
func (cc *ClusterCatalog) Validate() error {
	return cc.ValidateWith(ValidateOptions{ExtraHosts: ExtraEndpointHosts()})
}

// ValidateWith validates the catalog (spec 6.1.1) and returns a
// *ValidationError listing every problem.
func (cc *ClusterCatalog) ValidateWith(opts ValidateOptions) error {
	ve := &ValidationError{File: "clusters.yaml"}
	if cc == nil {
		ve.add("카탈로그가 비어 있습니다")
		return ve
	}
	if cc.APIVersion != APIVersion {
		ve.add("apiVersion 값이 올바르지 않습니다: %q (필요: %q)", cc.APIVersion, APIVersion)
	}
	if cc.Kind != KindClusterCatalog {
		ve.add("kind 값이 올바르지 않습니다: %q (필요: %q)", cc.Kind, KindClusterCatalog)
	}
	seen := map[string]int{}
	for i, c := range cc.Clusters {
		id := fmt.Sprintf("clusters[%d]", i)
		if c.Name != "" {
			id = fmt.Sprintf("clusters[%d](%s)", i, c.Name)
		}
		switch {
		case !nameRE.MatchString(c.Name):
			ve.add("%s: name은 ^[a-z0-9][a-z0-9-]{0,40}$ 형식이어야 합니다", id)
		case strings.HasSuffix(c.Name, "-ro") || strings.HasSuffix(c.Name, "-rw"):
			ve.add("%s: name은 -ro, -rw로 끝날 수 없습니다", id)
		}
		if j, dup := seen[c.Name]; dup && c.Name != "" {
			ve.add("%s: name이 중복됩니다(같은 name: clusters[%d])", id, j)
		} else {
			seen[c.Name] = i
		}
		if !eksNameRE.MatchString(c.EKSName) {
			ve.add("%s: eksName이 비어 있거나 형식이 올바르지 않습니다", id)
		}
		if !regionRE.MatchString(c.Region) {
			ve.add("%s: region %q 형식이 올바르지 않습니다", id, c.Region)
		}
		if !accountRE.MatchString(c.AccountID) {
			if cc.numericAccountID[i] {
				ve.add("%s: accountId는 12자리 숫자 문자열이어야 합니다(숫자로 해석되었습니다. 따옴표로 감싸세요. 예: accountId: \"011122223333\")", id)
			} else {
				ve.add("%s: accountId는 12자리 숫자 문자열이어야 합니다", id)
			}
		}
		if err := checkEndpoint(c.Endpoint, opts.ExtraHosts); err != nil {
			ve.add("%s: %v", id, err)
		}
		if err := checkCA(c.CertificateAuthorityData); err != nil {
			ve.add("%s: certificateAuthorityData: %v", id, err)
		}
		if c.DefaultNamespace != "" && !dnsLabelRE.MatchString(c.DefaultNamespace) {
			ve.add("%s: defaultNamespace %q 형식이 올바르지 않습니다", id, c.DefaultNamespace)
		}
		ro := c.Profile(RO)
		if ro == "" {
			ve.add("%s: access.ro.awsProfile은 필수입니다", id)
		} else if !profileRE.MatchString(ro) {
			ve.add("%s: access.ro.awsProfile %q 형식이 올바르지 않습니다", id, ro)
		}
		if c.Access.RW != nil {
			rw := c.Access.RW.AWSProfile
			switch {
			case rw == "":
				ve.add("%s: access.rw.awsProfile이 비어 있습니다(rw가 없으면 access.rw를 생략하세요)", id)
			case !profileRE.MatchString(rw):
				ve.add("%s: access.rw.awsProfile %q 형식이 올바르지 않습니다", id, rw)
			case rw == ro:
				ve.add("%s: access.ro와 access.rw의 awsProfile이 같습니다(%q)", id, rw)
			}
		}
	}
	return ve.orNil()
}

var dnsLabelRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// EndpointAllowed reports whether host:port is on the allow-list.
func EndpointAllowed(host, port string, extra []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, h := range extra {
		if host == strings.ToLower(h) {
			return true
		}
	}
	if port != "" && port != "443" {
		return false
	}
	for _, suffix := range []string{".eks.amazonaws.com", ".eks.amazonaws.com.cn"} {
		if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
			return true
		}
	}
	return false
}

func checkEndpoint(raw string, extra []string) error {
	if raw == "" {
		return fmt.Errorf("endpoint는 필수입니다")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("endpoint URL을 해석할 수 없습니다: %w", err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("endpoint는 https:// URL이어야 합니다")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return fmt.Errorf("endpoint에는 호스트와 포트만 쓸 수 있습니다")
	}
	if u.Hostname() == "" {
		return fmt.Errorf("endpoint에 호스트가 없습니다")
	}
	if !EndpointAllowed(u.Hostname(), u.Port(), extra) {
		port := u.Port()
		if port == "" {
			port = "443(기본값)"
		}
		return fmt.Errorf("endpoint가 허용 목록(*.eks.amazonaws.com, *.eks.amazonaws.com.cn, 포트 443)에 없습니다: 호스트 %q, 포트 %s", u.Hostname(), port)
	}
	return nil
}

func checkCA(b64 string) error {
	if strings.TrimSpace(b64) == "" {
		return fmt.Errorf("필수입니다")
	}
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return fmt.Errorf("base64로 디코드할 수 없습니다")
	}
	n := 0
	rest := der
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return fmt.Errorf("PEM 블록이 인증서가 아닙니다: %q", block.Type)
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return fmt.Errorf("인증서를 해석할 수 없습니다: %w", err)
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("PEM 인증서가 아닙니다")
	}
	if strings.TrimSpace(string(rest)) != "" {
		return fmt.Errorf("PEM 인증서 뒤에 알 수 없는 데이터가 있습니다")
	}
	return nil
}
