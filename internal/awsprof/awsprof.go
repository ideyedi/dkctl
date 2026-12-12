// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package awsprof reads the raw fields of AWS shared config profiles and
// classifies them (SSO, assume-role with MFA, other).
//
// It parses the shared config and credentials files itself instead of using
// config.LoadSharedConfigProfile: the SDK loader resolves source_profile
// chains, clears credential options on intermediate profiles and fails on
// incomplete chains, whereas dkctl needs the raw keys of every profile in the
// chain (and must still classify broken chains to print useful errors).
// File locations follow the SDK: $AWS_CONFIG_FILE and
// $AWS_SHARED_CREDENTIALS_FILE replace the defaults (~/.aws/config,
// ~/.aws/credentials).
package awsprof

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
)

// Kind classifies how a profile obtains credentials.
type Kind string

// Profile kinds (spec 6.1.8).
const (
	KindSSO            Kind = "sso"
	KindAssumeRoleMFA  Kind = "assume-role-mfa"
	KindOther          Kind = "other"
	maxChainDepth           = 8
	defaultProfileName      = "default"
)

// Files are the shared config and credentials file paths.
type Files struct {
	Config      string
	Credentials string
}

// DefaultFiles returns the files the AWS SDK would use, honouring
// AWS_CONFIG_FILE and AWS_SHARED_CREDENTIALS_FILE.
func DefaultFiles() Files {
	f := Files{
		Config:      config.DefaultSharedConfigFilename(),
		Credentials: config.DefaultSharedCredentialsFilename(),
	}
	if v := os.Getenv("AWS_CONFIG_FILE"); v != "" {
		f.Config = v
	}
	if v := os.Getenv("AWS_SHARED_CREDENTIALS_FILE"); v != "" {
		f.Credentials = v
	}
	return f
}

// Profile is a profile's raw keys (credentials file keys override config
// file keys, as in the SDK).
type Profile struct {
	Name          string
	Fields        map[string]string
	InConfig      bool
	InCredentials bool
}

// Get returns a field value ("" if absent).
func (p *Profile) Get(key string) string { return p.Fields[key] }

func (p *Profile) has(key string) bool { return p.Fields[key] != "" }

// IsAssumeRoleMFA reports role_arn together with mfa_serial.
func (p *Profile) IsAssumeRoleMFA() bool { return p.has("role_arn") && p.has("mfa_serial") }

// IsSSO reports an SSO profile (sso_session reference or legacy keys).
func (p *Profile) IsSSO() bool {
	return p.has("sso_session") || p.has("sso_start_url") || p.has("sso_account_id") || p.has("sso_role_name")
}

// DurationSeconds returns duration_seconds, if set and valid.
func (p *Profile) DurationSeconds() (time.Duration, bool) {
	v := p.Fields["duration_seconds"]
	if v == "" {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, false
	}
	return time.Duration(n) * time.Second, true
}

// Set is the parsed content of the shared files.
type Set struct {
	Files       Files
	profiles    map[string]*Profile
	ssoSessions map[string]map[string]string
}

// LoadDefault loads DefaultFiles().
func LoadDefault() (*Set, error) { return Load(DefaultFiles()) }

// Load parses the given files. Missing files are treated as empty.
func Load(files Files) (*Set, error) {
	s := &Set{Files: files, profiles: map[string]*Profile{}, ssoSessions: map[string]map[string]string{}}
	cfg, err := readINIFile(files.Config)
	if err != nil {
		return nil, fmt.Errorf("AWS config 파일을 읽을 수 없습니다(%s): %w", files.Config, err)
	}
	for _, sec := range cfg {
		switch {
		case sec.name == defaultProfileName:
			s.merge(defaultProfileName, sec.fields, true)
		case strings.HasPrefix(sec.name, "profile "):
			name := strings.TrimSpace(strings.TrimPrefix(sec.name, "profile "))
			if name != "" {
				s.merge(name, sec.fields, true)
			}
		case strings.HasPrefix(sec.name, "sso-session "):
			name := strings.TrimSpace(strings.TrimPrefix(sec.name, "sso-session "))
			if name != "" {
				s.ssoSessions[name] = sec.fields
			}
		}
	}
	creds, err := readINIFile(files.Credentials)
	if err != nil {
		return nil, fmt.Errorf("AWS credentials 파일을 읽을 수 없습니다(%s): %w", files.Credentials, err)
	}
	for _, sec := range creds {
		if sec.name != "" {
			s.merge(sec.name, sec.fields, false)
		}
	}
	return s, nil
}

func (s *Set) merge(name string, fields map[string]string, fromConfig bool) {
	p, ok := s.profiles[name]
	if !ok {
		p = &Profile{Name: name, Fields: map[string]string{}}
		s.profiles[name] = p
	}
	for k, v := range fields {
		p.Fields[k] = v
	}
	if fromConfig {
		p.InConfig = true
	} else {
		p.InCredentials = true
	}
}

// Exists reports whether profile is defined in either file.
func (s *Set) Exists(name string) bool { _, ok := s.profiles[name]; return ok }

// Get returns a profile.
func (s *Set) Get(name string) (*Profile, bool) { p, ok := s.profiles[name]; return p, ok }

// Names returns all profile names, sorted.
func (s *Set) Names() []string {
	out := make([]string, 0, len(s.profiles))
	for n := range s.profiles {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// SSOSession returns the [sso-session name] section.
func (s *Set) SSOSession(name string) (map[string]string, bool) {
	v, ok := s.ssoSessions[name]
	return v, ok
}

// ProfileNotFoundError reports a missing profile. Source is non-empty when
// the missing profile was referenced as source_profile by Source.
type ProfileNotFoundError struct {
	Profile string
	Source  string
}

func (e *ProfileNotFoundError) Error() string {
	if e.Source != "" {
		return fmt.Sprintf("AWS 프로필 '%s'의 source_profile '%s'가 없습니다", e.Source, e.Profile)
	}
	return fmt.Sprintf("AWS 프로필 '%s'가 없습니다", e.Profile)
}

// ErrChain is wrapped by source_profile cycle / depth errors.
var ErrChain = errors.New("source_profile 체인 오류")

// Resolution is the outcome of Resolve.
type Resolution struct {
	// Profile is the requested profile.
	Profile string
	// Kind is the classification.
	Kind Kind
	// Chain is the source_profile chain, requested profile first.
	Chain []string
	// Root is the last profile of the chain.
	Root string
	// SSOSession is the root's sso_session name ("" for legacy SSO).
	SSOSession string
	// MFASerial and MFAProfile identify the first profile of the chain that
	// has role_arn together with mfa_serial.
	MFASerial  string
	MFAProfile string
	// RoleDurations maps role_arn to duration_seconds for chain profiles
	// that set it.
	RoleDurations map[string]time.Duration
}

// SSOLoginArgs returns the `aws` arguments that log in the SSO root.
func (r *Resolution) SSOLoginArgs() []string {
	if r.SSOSession != "" {
		return []string{"sso", "login", "--sso-session", r.SSOSession}
	}
	return []string{"sso", "login", "--profile", r.Root}
}

// Resolve follows the source_profile chain of name (max depth 8; a cycle
// is an error) and classifies it:
//   - any chain profile with role_arn and mfa_serial -> assume-role-mfa;
//   - otherwise a root using sso_session or legacy SSO keys -> sso;
//   - everything else (static keys, credential_source, credential_process,
//     web_identity_token_file, ...) -> other.
//
// A profile whose source_profile is itself terminates the chain (the SDK
// assumes the role with that profile's own static keys).
func (s *Set) Resolve(name string) (*Resolution, error) {
	p, ok := s.profiles[name]
	if !ok {
		return nil, &ProfileNotFoundError{Profile: name}
	}
	r := &Resolution{Profile: name, RoleDurations: map[string]time.Duration{}}
	seen := map[string]bool{}
	for depth := 0; ; depth++ {
		if depth >= maxChainDepth {
			return nil, fmt.Errorf("%w: 프로필 '%s'의 source_profile 체인이 너무 깁니다(최대 %d)", ErrChain, name, maxChainDepth)
		}
		if seen[p.Name] {
			return nil, fmt.Errorf("%w: 프로필 '%s'의 source_profile 체인이 순환합니다(%s)", ErrChain, name, strings.Join(append(r.Chain, p.Name), " -> "))
		}
		seen[p.Name] = true
		r.Chain = append(r.Chain, p.Name)
		if p.IsAssumeRoleMFA() && r.MFASerial == "" {
			r.MFASerial = p.Get("mfa_serial")
			r.MFAProfile = p.Name
		}
		if arn := p.Get("role_arn"); arn != "" {
			if d, ok := p.DurationSeconds(); ok {
				r.RoleDurations[arn] = d
			}
		}
		src := p.Get("source_profile")
		if src == "" || src == p.Name {
			break
		}
		next, ok := s.profiles[src]
		if !ok {
			return nil, &ProfileNotFoundError{Profile: src, Source: p.Name}
		}
		p = next
	}
	root := s.profiles[r.Chain[len(r.Chain)-1]]
	r.Root = root.Name
	switch {
	case r.MFASerial != "":
		r.Kind = KindAssumeRoleMFA
	case root.IsSSO() && !root.has("credential_source") && !root.has("credential_process") && !root.has("web_identity_token_file"):
		r.Kind = KindSSO
		r.SSOSession = root.Get("sso_session")
	default:
		r.Kind = KindOther
	}
	return r, nil
}
