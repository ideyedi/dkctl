// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package catalog

import (
	"strings"
	"testing"
)

const stdYAML = `apiVersion: dkctl/v1
kind: Standard
schemaVersion: 1
minDkctlVersion: 0.1.0
k9s:
  defaultSkin: dkctl-default
  rwSkin: dkctl-rw
`

func TestParseStandard(t *testing.T) {
	s, err := ParseStandard([]byte(stdYAML))
	if err != nil {
		t.Fatal(err)
	}
	vc, err := s.Validate("0.1.0")
	if err != nil || vc.Skipped {
		t.Fatalf("vc=%+v err=%v", vc, err)
	}
	if got := strings.Join(s.SkinNames(), ","); got != "dkctl-default,dkctl-rw" {
		t.Fatalf("skins %s", got)
	}
	if _, err := ParseStandard([]byte(stdYAML + "extra: 1\n")); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestStandardValidateProblems(t *testing.T) {
	s, _ := ParseStandard([]byte(stdYAML))
	s.SchemaVersion = 2
	s.Kind = "X"
	s.K9s.RWSkin = "../evil"
	_, err := s.Validate("9.9.9")
	p := problemsOf(t, err)
	for _, want := range []string{"schemaVersion", "kind", "k9s.rwSkin"} {
		if !strings.Contains(p, want) {
			t.Errorf("missing %q in %s", want, p)
		}
	}
	s, _ = ParseStandard([]byte(stdYAML))
	s.MinDkctlVersion = "0.2.0"
	if _, err := s.Validate("0.1.9"); err == nil || !strings.Contains(err.Error(), "0.2.0 이상") {
		t.Fatalf("expected min version error, got %v", err)
	}
}

func TestCheckMinVersion(t *testing.T) {
	cases := []struct {
		min, cur string
		skipped  bool
		wantErr  bool
	}{
		{"0.1.0", "0.1.0", false, false},
		{"0.1.0", "0.1.0-snapshot", false, false},
		{"0.1.0", "v0.1.0-rc.1", false, false},
		{"0.1.0-rc.1", "0.1.0", false, false},
		{"0.1.0", "0.2.0", false, false},
		{"0.1.0", "1.0.0", false, false},
		{"0.2.0", "0.1.9", false, true},
		{"1.0.0", "0.9.9-snapshot", false, true},
		{"0.1.1", "0.1.0", false, true},
		{"0.1.0", "dev", true, false},
		{"0.1.0", "", true, false},
		{"0.1.0", "0.0.0-snapshot", true, false},
		{"0.1.0", "unknown", true, false},
		{"", "0.0.1", false, false},
		{"bogus", "0.1.0", false, true},
		{"1.2", "1.2.0", false, true},
	}
	for _, c := range cases {
		vc, err := CheckMinVersion(c.min, c.cur)
		if (err != nil) != c.wantErr || vc.Skipped != c.skipped {
			t.Errorf("CheckMinVersion(%q,%q) = %+v, %v", c.min, c.cur, vc, err)
		}
		if vc.Skipped && vc.Warning == "" {
			t.Errorf("skip without warning for %q", c.cur)
		}
	}
}

func TestParseCore(t *testing.T) {
	got, err := ParseCore("v1.37.4+build.1")
	if err != nil || got != [3]int{1, 37, 4} {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"1.2.x", "1..2", "-1.0.0", "1.2.3.4"} {
		if _, err := ParseCore(bad); err == nil {
			t.Errorf("ParseCore(%q) accepted", bad)
		}
	}
}
