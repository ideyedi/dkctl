// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build dkctltest

package standard

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestAllowedSignersTestOverride(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	writeFile(t, empty, "")
	comments := filepath.Join(dir, "comments")
	writeFile(t, comments, "# no keys\n\n")
	signer := "owner namespaces=\"git\" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\n"
	one := filepath.Join(dir, "one")
	writeFile(t, one, signer)

	t.Setenv(EnvTestAllowedSigners, "")
	data, enabled := allowedSigners()
	if !bytes.Equal(data, embeddedAllowedSigners) || enabled != hasSigner(embeddedAllowedSigners) {
		t.Errorf("unset: must use the embedded file, got %q %v", data, enabled)
	}
	for _, f := range []string{empty, comments} {
		t.Setenv(EnvTestAllowedSigners, f)
		if _, enabled := allowedSigners(); enabled {
			t.Errorf("%s: verification must be disabled", filepath.Base(f))
		}
	}
	t.Setenv(EnvTestAllowedSigners, one)
	if data, enabled := allowedSigners(); !enabled || string(data) != signer {
		t.Errorf("one signer: %q %v", data, enabled)
	}
	t.Setenv(EnvTestAllowedSigners, filepath.Join(dir, "missing"))
	if data, enabled := allowedSigners(); !enabled || !strings.Contains(string(data), "invalid") {
		t.Errorf("missing file must keep verification on and never verify: %q %v", data, enabled)
	}
}

// TestSyncTestOverrideEmptyFileDisables checks the end-to-end effect: an
// empty override file lets an unsigned commit sync with the warning.
func TestSyncTestOverrideEmptyFileDisables(t *testing.T) {
	p, url := syncSetupWithOverride(t)
	empty := filepath.Join(t.TempDir(), "allowed_signers")
	writeFile(t, empty, "")
	t.Setenv(EnvTestAllowedSigners, empty)
	var stderr strings.Builder
	if _, err := Sync(t.Context(), p, SyncOptions{Repo: url, Ref: "stable", Stderr: &stderr}); err != nil {
		t.Fatalf("sync: %v\n%s", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "서명을 확인하지 않습니다") {
		t.Errorf("missing disabled-verification warning: %q", stderr.String())
	}
}
