// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteStateAnnotatedTag(t *testing.T) {
	newHome(t)
	isolateGitConfig(t, "")
	repo := newFixtureRepo(t)
	first := gitT(t, repo, "rev-parse", "HEAD")
	gitT(t, repo, "tag", "-a", "-m", "release", "v1")
	gitT(t, repo, "tag", "light")
	tagObj := gitT(t, repo, "rev-parse", "v1")
	if tagObj == first {
		t.Fatal("v1 must be an annotated tag object")
	}
	gitT(t, repo, "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", "next")
	next := gitT(t, repo, "rev-parse", "HEAD")
	url := fileURLForTest(repo)

	cases := []struct {
		ref, commit string
		want        RemoteState
		remote      string
		reason      string
	}{
		{"v1", first, RemoteLatest, first, ""},
		{"v1", next, RemoteBehind, first, ""},
		{"light", first, RemoteLatest, first, ""},
		{"stable", next, RemoteLatest, next, ""},
		{"stable", first, RemoteBehind, next, ""},
		{"nope", first, RemoteUnknown, "", "ref가 원격에 없음"},
	}
	for _, c := range cases {
		got, remote, reason := remoteState(t.Context(), url, c.ref, c.commit)
		if got != c.want || remote != c.remote || reason != c.reason {
			t.Errorf("%s @ %s: got %s %s %q, want %s %s %q", c.ref, c.commit[:7], got, remote, reason, c.want, c.remote, c.reason)
		}
	}
	// An unreachable repository is not "ref missing".
	got, _, reason := remoteState(t.Context(), fileURLForTest(filepath.Join(t.TempDir(), "none.git")), "stable", first)
	// git's specific cause is kept, not only its generic last line.
	if got != RemoteUnknown || !strings.Contains(reason, "does not appear to be a git repository") {
		t.Errorf("unreachable: %s %q", got, reason)
	}
}
