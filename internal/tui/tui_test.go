// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package tui

import (
	"reflect"
	"testing"
)

func TestSplitDkctlFlags(t *testing.T) {
	cases := []struct {
		in   []string
		dir  string
		rest []string
		err  bool
	}{
		{nil, "", []string{}, false},
		{[]string{"-c", "pods"}, "", []string{"-c", "pods"}, false},
		{[]string{"--dkctl-k9s-dir", "/x", "-c", "pods"}, "/x", []string{"-c", "pods"}, false},
		{[]string{"-c", "pods", "--dkctl-k9s-dir=/y"}, "/y", []string{"-c", "pods"}, false},
		{[]string{"--", "--dkctl-k9s-dir", "/x"}, "", []string{"--", "--dkctl-k9s-dir", "/x"}, false},
		{[]string{"--dkctl-k9s-dir"}, "", nil, true},
		{[]string{"--dkctl-k9s-dir="}, "", nil, true},
	}
	for _, c := range cases {
		dir, rest, err := SplitDkctlFlags(c.in)
		if (err != nil) != c.err {
			t.Fatalf("%q: err=%v", c.in, err)
		}
		if c.err {
			continue
		}
		if dir != c.dir || !reflect.DeepEqual(rest, c.rest) {
			t.Errorf("%q: got (%q,%q) want (%q,%q)", c.in, dir, rest, c.dir, c.rest)
		}
		if rest == nil {
			t.Errorf("%q: rest must not be nil", c.in)
		}
	}
}

func TestNeedsCluster(t *testing.T) {
	cases := map[string]struct {
		args []string
		want bool
	}{
		"empty":           {[]string{}, true},
		"info":            {[]string{"info"}, false},
		"version":         {[]string{"version", "-s"}, false},
		"help":            {[]string{"help"}, false},
		"completion":      {[]string{"completion", "bash"}, false},
		"-h":              {[]string{"-c", "pods", "-h"}, false},
		"--help":          {[]string{"--help"}, false},
		"command flag":    {[]string{"-c", "info"}, true},
		"context flag":    {[]string{"--context", "version"}, true},
		"flags then info": {[]string{"--readonly", "info"}, false},
		"pods":            {[]string{"-c", "pods", "--context", "x-ro"}, true},
	}
	for name, c := range cases {
		if got := NeedsCluster(c.args); got != c.want {
			t.Errorf("%s: NeedsCluster(%q)=%v want %v", name, c.args, got, c.want)
		}
	}
}

func TestContextArg(t *testing.T) {
	if got := ContextArg([]string{"-c", "pods", "--context", "a-rw"}); got != "a-rw" {
		t.Fatal(got)
	}
	if got := ContextArg([]string{"--context=b-ro"}); got != "b-ro" {
		t.Fatal(got)
	}
	if got := ContextArg([]string{"--", "--context", "x"}); got != "" {
		t.Fatal(got)
	}
}
