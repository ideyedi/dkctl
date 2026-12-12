// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build dkctltest

package standard

import "os"

// EnvTestAllowedSigners names an allowed_signers file that replaces the
// embedded one. It exists only in binaries built with -tags dkctltest
// (integration tests); regular builds never read it.
//
//   - unset or "": the embedded trust/allowed_signers is used.
//   - an empty file (or one with only comments): verification is disabled,
//     with the usual warning, whatever the embedded file holds. Tests that
//     sync unsigned fixture commits use this.
//   - a file with signers: those signers are required.
//   - an unreadable path: verification stays on and always fails.
const EnvTestAllowedSigners = "DKCTL_TEST_ALLOWED_SIGNERS"

func init() {
	allowedSignersOverride = func() ([]byte, bool) {
		path := os.Getenv(EnvTestAllowedSigners)
		if path == "" {
			return nil, false
		}
		data, err := os.ReadFile(path) //nolint:gosec // G703: test-only path from the test environment
		if err != nil {
			// A broken test setup must not silently disable verification:
			// use content that can never verify.
			return []byte("# unreadable " + EnvTestAllowedSigners + "\ninvalid invalid invalid\n"), true
		}
		return data, true
	}
}
