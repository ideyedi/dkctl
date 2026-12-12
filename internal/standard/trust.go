// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	_ "embed"
	"strings"
)

// embeddedAllowedSigners is the allowed_signers file (SSH public keys that
// may sign standard repository commits). It is filled in and committed by
// the repository owner; an empty file disables verification with a
// warning (6.2.2 step 5).
//
//go:embed trust/allowed_signers
var embeddedAllowedSigners []byte

// allowedSignersOverride, when non-nil, replaces the embedded file. It is
// only set by the dkctltest build (DKCTL_TEST_ALLOWED_SIGNERS) and by unit
// tests.
var allowedSignersOverride func() ([]byte, bool)

// allowedSigners returns the effective allowed_signers content and whether
// signature verification is enabled.
func allowedSigners() ([]byte, bool) {
	data := embeddedAllowedSigners
	if allowedSignersOverride != nil {
		if d, ok := allowedSignersOverride(); ok {
			data = d
		}
	}
	return data, hasSigner(data)
}

// hasSigner reports whether data has at least one non-comment line.
func hasSigner(data []byte) bool {
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			return true
		}
	}
	return false
}
