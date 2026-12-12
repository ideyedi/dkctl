// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration

package integration

import (
	"os"
	"testing"

	"github.com/ideyedi/dkctl/test/testenv"
)

// TestMain removes the dkctl binaries built by testenv.BuildDkctl (about
// 200MB each) from the temp directory after the run.
func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}

// dkctlBin returns the dkctl binary for integration tests. It is always
// built with the dkctltest tag so DKCTL_TEST_ALLOWED_SIGNERS can replace
// the embedded trust/allowed_signers (6.2.2 step 5): tests that sync
// unsigned fixture commits keep working once the owner commits a key.
// Using one tag set for every test also means a single build per run.
func dkctlBin(t *testing.T) string {
	t.Helper()
	return testenv.BuildDkctl(t, "dkctltest")
}
