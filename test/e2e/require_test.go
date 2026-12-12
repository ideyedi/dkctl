// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build e2e

package e2e

import "testing"

// TestClusterRequired fixes when a missing cluster fails the e2e run
// instead of skipping every test.
func TestClusterRequired(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{}, false},
		{map[string]string{"CI": "true"}, true},
		{map[string]string{"CI": "1"}, true},
		{map[string]string{"CI": "false"}, false},
		{map[string]string{"CI": "0"}, false},
		{map[string]string{"DKCTL_E2E_REQUIRE": "1"}, true},
		{map[string]string{"DKCTL_E2E_REQUIRE": "0"}, false},
		{map[string]string{"CI": "false", "DKCTL_E2E_REQUIRE": "1"}, true},
	} {
		if got := clusterRequired(func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("clusterRequired(%v) = %v, want %v", c.env, got, c.want)
		}
	}
}
