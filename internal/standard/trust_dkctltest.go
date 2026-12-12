// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build dkctltest

package standard

import "os"

// EnvTestAllowedSigners names an allowed_signers file that replaces the
// embedded one. It exists only in binaries built with -tags dkctltest
// (integration tests); regular builds never read it.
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
