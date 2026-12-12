// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build unix

package standard

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
)

func TestManifestRejectsFIFO(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.yaml"), "a: 1\n")
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Skip(err)
	}
	_, err := buildManifest(dir)
	var ue *UnsafePathError
	if !errors.As(err, &ue) {
		t.Fatalf("fifo not rejected: %v", err)
	}
}
