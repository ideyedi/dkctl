// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"regexp"
	"strings"
)

// urlPattern matches scheme://[userinfo@]rest[?query][#fragment] inside
// arbitrary text. The match stops at whitespace and quotes so URLs quoted in
// git messages ('https://...') are handled. The userinfo group is greedy
// within the authority so it extends to the last '@' before the path (an
// unencoded '@' in a password must not leak the rest of it).
var urlPattern = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^/\s'"<>?#]*@)?([^\s'"<>?#]*)(\?[^\s'"<>#]*)?(#[^\s'"<>]*)?`)

// RedactURL replaces the userinfo of every URL in s with *** and removes
// query strings and fragments (spec 12.4). Text without a URL, such as a
// local path or an scp-like git address (git@host:path), is returned
// unchanged.
func RedactURL(s string) string {
	return urlPattern.ReplaceAllStringFunc(s, func(m string) string {
		sub := urlPattern.FindStringSubmatch(m)
		out := sub[1]
		if sub[2] != "" {
			out += "***@"
		}
		return out + sub[3]
	})
}

// RedactGitStderr applies RedactURL to every line of git's stderr before it
// is shown to the user or logged.
func RedactGitStderr(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = RedactURL(l)
	}
	return strings.Join(lines, "\n")
}
