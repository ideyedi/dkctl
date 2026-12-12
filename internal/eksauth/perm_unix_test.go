// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build !windows

package eksauth

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// fakeFileInfo is an os.FileInfo with a chosen mode and owner.
type fakeFileInfo struct {
	mode fs.FileMode
	sys  any
}

func (f fakeFileInfo) Name() string       { return "cache.json" }
func (f fakeFileInfo) Size() int64        { return 1 }
func (f fakeFileInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return f.sys }

// TestFileSecureOwner covers the other-owner case of the cache protection
// (spec M3, 6.1.6): a 0600 regular file owned by another uid is not
// trusted.
func TestFileSecureOwner(t *testing.T) {
	uid := os.Getuid()
	other := uid + 1
	if uid != 0 {
		other = 0
	}
	cases := []struct {
		name string
		fi   fakeFileInfo
		want bool
	}{
		{"own 0600", fakeFileInfo{0o600, &syscall.Stat_t{Uid: uint32(uid)}}, true}, //nolint:gosec // uid fits uint32
		{"other owner 0600", fakeFileInfo{0o600, &syscall.Stat_t{Uid: uint32(other)}}, false},
		{"own 0644", fakeFileInfo{0o644, &syscall.Stat_t{Uid: uint32(uid)}}, false},                     //nolint:gosec // uid fits uint32
		{"own symlink", fakeFileInfo{fs.ModeSymlink | 0o600, &syscall.Stat_t{Uid: uint32(uid)}}, false}, //nolint:gosec // uid fits uint32
		{"no owner info", fakeFileInfo{0o600, nil}, false},
	}
	for _, c := range cases {
		if got := fileSecure(c.fi); got != c.want {
			t.Errorf("%s: fileSecure = %v, want %v", c.name, got, c.want)
		}
	}

	// A real file of the current user is trusted; the fake owner check
	// above uses the same Stat_t type the real one does.
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	if !fileSecure(fi) {
		t.Fatal("own 0600 file must be trusted")
	}
}
