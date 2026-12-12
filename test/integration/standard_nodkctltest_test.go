// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration && !dkctltest

package integration

import "testing"

// TestStandardNeedsDkctltestTag reports that the standard configuration
// integration tests were skipped: they sync unsigned fixture commits and
// need DKCTL_TEST_ALLOWED_SIGNERS, which only dkctltest builds read.
func TestStandardNeedsDkctltestTag(t *testing.T) {
	t.Skip("standard 통합 테스트는 -tags 'integration dkctltest'로 실행하세요")
}
