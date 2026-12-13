// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"strings"

	"github.com/ideyedi/dkctl/internal/catalog"
)

// RedactURL replaces the userinfo of every URL in s with *** and removes
// query strings and fragments (spec 12.4). Text without a URL, such as a
// local path or an scp-like git address (git@host:path), is returned
// unchanged.
func RedactURL(s string) string { return catalog.RedactURL(s) }

// RedactGitStderr applies RedactURL to every line of git's stderr before it
// is shown to the user or logged.
func RedactGitStderr(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = RedactURL(l)
	}
	return strings.Join(lines, "\n")
}
