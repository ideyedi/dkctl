// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package awsprof

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fixtures(t *testing.T) Files {
	t.Helper()
	dir := filepath.Join("..", "..", "test", "testdata", "aws")
	return Files{Config: filepath.Join(dir, "config"), Credentials: filepath.Join(dir, "credentials")}
}

func TestKindTable(t *testing.T) {
	s, err := Load(fixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join("..", "..", "test", "testdata", "aws", "kinds.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		col := strings.Split(line, "\t")
		if len(col) != 4 {
			t.Fatalf("bad fixture line %q", line)
		}
		n++
		name, kind, root, extra := col[0], col[1], col[2], col[3]
		t.Run(name, func(t *testing.T) {
			r, err := s.Resolve(name)
			if kind == "error" {
				if err == nil {
					t.Fatalf("expected error, got %+v", r)
				}
				switch {
				case extra == "ERR:chain":
					if !errors.Is(err, ErrChain) {
						t.Fatalf("want chain error, got %v", err)
					}
				case strings.HasPrefix(extra, "ERR:source:"):
					var pe *ProfileNotFoundError
					if !errors.As(err, &pe) || pe.Source == "" || pe.Profile != strings.TrimPrefix(extra, "ERR:source:") {
						t.Fatalf("want source-profile error, got %v", err)
					}
				case strings.HasPrefix(extra, "ERR:missing:"):
					var pe *ProfileNotFoundError
					if !errors.As(err, &pe) || pe.Source != "" {
						t.Fatalf("want missing-profile error, got %v", err)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(r.Kind) != kind {
				t.Errorf("kind=%s want %s (chain %v)", r.Kind, kind, r.Chain)
			}
			if r.Root != root {
				t.Errorf("root=%s want %s", r.Root, root)
			}
			if kind == "sso" {
				if got := strings.Join(r.SSOLoginArgs(), "|"); got != extra {
					t.Errorf("sso args=%s want %s", got, extra)
				}
			}
		})
	}
	if n < 10 {
		t.Fatalf("too few fixtures: %d", n)
	}
}

func TestMFAAndDurations(t *testing.T) {
	s, err := Load(fixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Resolve("role-of-role-mfa")
	if err != nil {
		t.Fatal(err)
	}
	if r.MFAProfile != "role-mfa" || r.MFASerial != "arn:aws:iam::111122223333:mfa/example-user" {
		t.Fatalf("mfa = %s %s", r.MFAProfile, r.MFASerial)
	}
	if !reflect.DeepEqual(r.Chain, []string{"role-of-role-mfa", "role-mfa", "static"}) {
		t.Fatalf("chain %v", r.Chain)
	}
	if d := r.RoleDurations["arn:aws:iam::111122223333:role/eks-rw"]; d != 2*time.Hour {
		t.Fatalf("duration %v", d)
	}
}

func TestExistsAndMerge(t *testing.T) {
	s, err := Load(fixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"default", "static", "role-mfa", "creds-only", "self-ref"} {
		if !s.Exists(n) {
			t.Errorf("%s should exist", n)
		}
	}
	if s.Exists("corp") {
		t.Error("sso-session section must not be a profile")
	}
	p, _ := s.Get("self-ref")
	if !p.InConfig || !p.InCredentials || p.Get("aws_access_key_id") == "" || p.Get("role_arn") == "" {
		t.Fatalf("merge failed: %+v", p)
	}
	p, _ = s.Get("with-services")
	if p.Get("region") != "eu-west-1" || p.Get("max_concurrent_requests") != "" {
		t.Fatalf("sub-properties leaked: %+v", p.Fields)
	}
	if _, ok := s.SSOSession("corp"); !ok {
		t.Fatal("sso-session not parsed")
	}
}

func TestMissingFilesAreEmpty(t *testing.T) {
	d := t.TempDir()
	s, err := Load(Files{Config: filepath.Join(d, "nope"), Credentials: filepath.Join(d, "nope2")})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Names()) != 0 {
		t.Fatal("expected no profiles")
	}
}

func TestDefaultFilesEnv(t *testing.T) {
	t.Setenv("AWS_CONFIG_FILE", "/x/config")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "/x/creds")
	f := DefaultFiles()
	if f.Config != "/x/config" || f.Credentials != "/x/creds" {
		t.Fatalf("%+v", f)
	}
}

func TestDepthLimit(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 10; i++ {
		b.WriteString("[profile p")
		b.WriteString(string(rune('a' + i)))
		b.WriteString("]\nrole_arn = arn:aws:iam::111122223333:role/r\nsource_profile = p")
		b.WriteString(string(rune('a' + i + 1)))
		b.WriteString("\n")
	}
	b.WriteString("[profile pk]\naws_access_key_id = AKIAIOSFODNN7EXAMPLE\n")
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(Files{Config: p})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve("pa"); !errors.Is(err, ErrChain) {
		t.Fatalf("expected depth error, got %v", err)
	}
	if r, err := s.Resolve("pi"); err != nil || r.Root != "pk" {
		t.Fatalf("short chain: %v %+v", err, r)
	}
}

// The placeholder ends each message so no particle has to follow a name.
func TestProfileNotFoundErrorMessage(t *testing.T) {
	if got := (&ProfileNotFoundError{Profile: "nope"}).Error(); got != "AWS 프로필이 없습니다: nope" {
		t.Errorf("missing: %q", got)
	}
	if got := (&ProfileNotFoundError{Profile: "base", Source: "dev"}).Error(); got != "AWS 프로필 'dev'의 source_profile이 없습니다: base" {
		t.Errorf("source: %q", got)
	}
}
