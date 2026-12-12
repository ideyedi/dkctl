// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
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
	}{
		{"v1", first, RemoteLatest, first},
		{"v1", next, RemoteBehind, first},
		{"light", first, RemoteLatest, first},
		{"stable", next, RemoteLatest, next},
		{"stable", first, RemoteBehind, next},
		{"nope", first, RemoteUnknown, ""},
	}
	for _, c := range cases {
		got, remote := remoteState(t.Context(), url, c.ref, c.commit)
		if got != c.want || remote != c.remote {
			t.Errorf("%s @ %s: got %s %s, want %s %s", c.ref, c.commit[:7], got, remote, c.want, c.remote)
		}
	}
}
