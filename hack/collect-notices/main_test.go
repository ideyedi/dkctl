// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectMergeRender(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	dirFork := filepath.Join(root, "fork")
	for _, d := range []string{dirA, dirB, dirFork} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dirA, "NOTICE"), "A notice\n")
	write(filepath.Join(dirA, "NOTICE.go"), "not a notice")
	write(filepath.Join(dirFork, "NOTICE.txt"), "fork notice")

	goList := func(withWin bool) string {
		s := `{"ImportPath":"fmt","Standard":true}
{"ImportPath":"example.com/a/sub","Module":{"Path":"example.com/a","Version":"v1.0.0","Dir":"` + dirA + `"}}
{"ImportPath":"example.com/k9s/cmd","Module":{"Path":"example.com/k9s","Version":"v0.60.0","Dir":"/nonexistent","Replace":{"Path":"example.com/fork","Version":"v0.60.0-dkctl.1","Dir":"` + dirFork + `"}}}
{"ImportPath":"example.com/main","Module":{"Path":"example.com/main","Main":true,"Dir":"/x"}}
`
		if withWin {
			s += `{"ImportPath":"example.com/b","Module":{"Path":"example.com/b","Version":"v2.0.0","Dir":"` + dirB + `"}}
`
		}
		return s
	}
	report := `example.com/a/sub,https://github.com/o/a/blob/v1.0.0/LICENSE,Apache-2.0
example.com/b,https://github.com/o/b/blob/v2.0.0/LICENSE,MPL-2.0
example.com/k9s,https://github.com/o/fork/blob/v0.60.0-dkctl.1/LICENSE,Apache-2.0
`
	rl, err := parseReport(strings.NewReader(report))
	if err != nil {
		t.Fatal(err)
	}

	linuxMods, err := parseGoList(strings.NewReader(goList(false)))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := linuxMods["example.com/main"]; ok {
		t.Fatal("main module must be skipped")
	}
	if got := linuxMods["example.com/k9s"]; got.Dir != dirFork || got.Version != "v0.60.0-dkctl.1" {
		t.Fatalf("replace not applied: %+v", got)
	}
	winMods, err := parseGoList(strings.NewReader(goList(true)))
	if err != nil {
		t.Fatal(err)
	}
	lin, err := collect("linux_amd64", linuxMods, rl)
	if err != nil {
		t.Fatal(err)
	}
	win, err := collect("windows_amd64", winMods, rl)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lin.Modules["example.com/b"]; ok {
		t.Fatal("report rows for unlinked modules must not add modules")
	}
	mods := merge([]*Report{lin, win})
	if len(mods) != 3 {
		t.Fatalf("merged %d modules", len(mods))
	}
	if got := mods["example.com/a"].Targets; len(got) != 2 {
		t.Fatalf("targets %v", got)
	}
	if !mods["example.com/b"].Reciprocal() || mods["example.com/a"].Reciprocal() {
		t.Fatal("reciprocal classification")
	}
	var b bytes.Buffer
	if err := render(&b, mods, 2); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"example.com/a v1.0.0 (NOTICE)", "A notice",
		"example.com/k9s v0.60.0-dkctl.1 (NOTICE.txt)", "fork notice",
		"- example.com/b v2.0.0\n  License: MPL-2.0\n  Source:  https://github.com/o/b (v2.0.0)\n  Targets: windows_amd64",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "not a notice") {
		t.Error("NOTICE.go must not be collected")
	}
	// Each module appears once in the reciprocal section.
	if strings.Count(out, "- example.com/b ") != 1 {
		t.Error("duplicate reciprocal entry")
	}
}

func TestSourceFromLicenseURL(t *testing.T) {
	cases := map[string]string{
		"https://github.com/o/r/blob/v1.2.3/LICENSE":         "https://github.com/o/r (v1.2.3)",
		"https://gitlab.com/o/r/-/blob/v1/LICENSE":           "https://gitlab.com/o/r (v1)",
		"https://cs.opensource.google/go/x/sys/+/v0:LICENSE": "",
		"Unknown": "",
	}
	for in, want := range cases {
		if got := sourceFromLicenseURL(in); got != want {
			t.Errorf("%s: got %q want %q", in, got, want)
		}
	}
}
