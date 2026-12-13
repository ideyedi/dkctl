// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestStripGlobalFlags(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		g    GlobalFlags
		rest []string
	}{
		{"none", []string{"get", "po"}, GlobalFlags{}, []string{"get", "po"}},
		{"empty", []string{}, GlobalFlags{}, []string{}},
		{"nil", nil, GlobalFlags{}, []string{}},
		{"home space", []string{"--home", "/x", "get", "po"}, GlobalFlags{Home: "/x"}, []string{"get", "po"}},
		{"home eq", []string{"--home=/x", "get"}, GlobalFlags{Home: "/x"}, []string{"get"}},
		{"log space", []string{"--log-level", "debug", "get"}, GlobalFlags{LogLevel: "debug"}, []string{"get"}},
		{"log eq", []string{"--log-level=info", "get"}, GlobalFlags{LogLevel: "info"}, []string{"get"}},
		{"all four forms", []string{"--home", "/a", "--log-level=debug", "--home=/b", "--log-level", "info", "x"}, GlobalFlags{Home: "/b", LogLevel: "info"}, []string{"x"}},
		{"only globals", []string{"--home", "/x"}, GlobalFlags{Home: "/x"}, []string{}},
		// kubectl/k9s flags after the globals are left alone, including a
		// later --home which belongs to the downstream tool.
		{"kubectl flags after", []string{"--home", "/x", "-n", "kube-system", "get", "po", "--home", "/y"}, GlobalFlags{Home: "/x"}, []string{"-n", "kube-system", "get", "po", "--home", "/y"}},
		{"k9s flags after", []string{"--log-level=warn", "-c", "pods", "--context", "a-ro"}, GlobalFlags{LogLevel: "warn"}, []string{"-c", "pods", "--context", "a-ro"}},
		{"stops at first non-global", []string{"get", "--home", "/x"}, GlobalFlags{}, []string{"get", "--home", "/x"}},
		{"single dash not global", []string{"-home", "/x"}, GlobalFlags{}, []string{"-home", "/x"}},
		{"double dash", []string{"--", "--home", "/x"}, GlobalFlags{}, []string{"--", "--home", "/x"}},
		{"home value with spaces", []string{"--home", "/a b/c", "version"}, GlobalFlags{Home: "/a b/c"}, []string{"version"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g, rest, err := StripGlobalFlags(c.in)
			if err != nil {
				t.Fatal(err)
			}
			if g != c.g {
				t.Fatalf("globals %+v want %+v", g, c.g)
			}
			if rest == nil || !reflect.DeepEqual(rest, c.rest) {
				t.Fatalf("rest %#v want %#v", rest, c.rest)
			}
		})
	}
}

func TestStripGlobalFlagsRestIsACopy(t *testing.T) {
	in := []string{"--home", "/x", "get"}
	_, rest, _ := StripGlobalFlags(in)
	rest[0] = "changed"
	if in[2] != "get" {
		t.Fatal("rest aliases the input slice")
	}
}

func TestStripGlobalFlagsMissingValue(t *testing.T) {
	for _, in := range [][]string{
		{"--home"},
		{"--log-level"},
		{"--home", "/x", "--log-level"},
		{"--home="},
		{"--log-level="},
		{"--home", ""},
	} {
		_, rest, err := StripGlobalFlags(in)
		if err == nil {
			t.Errorf("%q: expected error", in)
			continue
		}
		if !errors.Is(err, ErrMissingFlagValue) {
			t.Errorf("%q: error %v is not ErrMissingFlagValue", in, err)
		}
		if ExitCode(err) != 1 {
			t.Errorf("%q: exit code %d", in, ExitCode(err))
		}
		if rest != nil {
			t.Errorf("%q: rest %q", in, rest)
		}
		// One line naming the flag, e.g. "--home 플래그 값이 없습니다".
		if msg := err.Error(); strings.Contains(msg, "\n") || !strings.HasPrefix(msg, "--") || !strings.HasSuffix(msg, " "+ErrMissingFlagValue.Error()) {
			t.Errorf("%q: message %q", in, msg)
		}
	}
}

func TestRootEmptyHomeFlagIsUsageError(t *testing.T) {
	_, errOut, code := run(t, "--home=", "version")
	if code != 1 || errOut != "--home 플래그 값이 없습니다" {
		t.Fatalf("code %d err %q", code, errOut)
	}
}
