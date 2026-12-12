// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import "testing"

func TestRedactURL(t *testing.T) {
	cases := map[string]string{
		"https://github.com/org/repo.git":                     "https://github.com/org/repo.git",
		"https://user:tok3n@github.com/org/repo.git":          "https://***@github.com/org/repo.git",
		"https://x-access-token@host.example/r.git?private=1": "https://***@host.example/r.git",
		"https://host.example/r.git?token=abc#frag":           "https://host.example/r.git",
		"ssh://git@host.example:22/r.git":                     "ssh://***@host.example:22/r.git",
		"git@host.example:org/r.git":                          "git@host.example:org/r.git",
		"/srv/standard-repo":                                  "/srv/standard-repo",
		"file:///srv/standard-repo":                           "file:///srv/standard-repo",
		"":                                                    "",
		"see 'https://u:p@h.example/x?y=1' now":               "see 'https://***@h.example/x' now",
		"https://user:p@ss@host/x":                            "https://***@host/x",
		"https://u:a@b@c@host:443/x?t=1":                      "https://***@host:443/x",
		"https://host/x@y":                                    "https://host/x@y",
	}
	for in, want := range cases {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactGitStderr(t *testing.T) {
	in := "Cloning into 'x'...\n" +
		"fatal: unable to access 'https://user:secret@host.example/r.git/': Could not resolve host: host.example\n" +
		"remote: see https://host.example/help?sig=abc\n"
	want := "Cloning into 'x'...\n" +
		"fatal: unable to access 'https://***@host.example/r.git/': Could not resolve host: host.example\n" +
		"remote: see https://host.example/help\n"
	if got := RedactGitStderr(in); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
