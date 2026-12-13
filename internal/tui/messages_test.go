// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package tui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// particleAfterVerb matches a Korean particle that depends on the last
// sound of the word before it (은/는, 이/가, 을/를, 와/과, (으)로) right
// after a format verb, optionally behind a closing quote or parenthesis.
// The word is only known at run time, so the particle can be wrong.
var particleAfterVerb = regexp.MustCompile(`%[sqvd]['")]*(은|는|이 |가|을|를|와|과|으로|로)`)

// TestNoParticleAfterPlaceholder checks the user-facing messages of the
// dkctl tui and k9s config code.
func TestNoParticleAfterPlaceholder(t *testing.T) {
	var files []string
	for _, pat := range []string{"*.go", "../k9scfg/*.go", "../cli/tui.go"} {
		m, err := filepath.Glob(pat)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	if len(files) < 5 {
		t.Fatalf("source files not found: %v", files)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		bb, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(bb), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if m := particleAfterVerb.FindString(line); m != "" {
				t.Errorf("%s:%d: particle after a placeholder (%q): %s", f, i+1, m, strings.TrimSpace(line))
			}
		}
	}
}

func TestRedactArgs(t *testing.T) {
	in := []string{"--context", "a", "--token", "SECRET1", "--token=SECRET2", "--password", "SECRET3",
		"--password=SECRET4", "-n", "default", "--tokenx=keep", "--token"}
	got := redactArgs(in)
	want := []string{"--context", "a", "--token", "***", "--token=***", "--password", "***",
		"--password=***", "-n", "default", "--tokenx=keep", "--token"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("redactArgs = %q, want %q", got, want)
	}
	if in[3] != "SECRET1" {
		t.Fatal("redactArgs changed its input")
	}
}
