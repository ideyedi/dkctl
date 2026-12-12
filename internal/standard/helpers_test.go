// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/test/testenv"
)

// fixtureDir is test/testdata/standard-repo.
func fixtureDir(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "test", "testdata", "standard-repo")
}

// copyTree copies src into dst (regular files and directories only).
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// newHome returns isolated dkctl paths (testenv isolates HOME, KUBECONFIG,
// AWS and XDG variables).
func newHome(t *testing.T) home.Paths {
	t.Helper()
	e := testenv.New(t)
	return home.Paths{Root: e.DkctlHome}
}

// installFixture puts the fixture into current/ and writes a matching
// state.json, as a successful sync would.
func installFixture(t *testing.T, p home.Paths, commit string) *State {
	t.Helper()
	copyTree(t, fixtureDir(t), p.StandardCurrent())
	files, err := buildManifest(p.StandardCurrent())
	if err != nil {
		t.Fatal(err)
	}
	st := &State{Repo: "file:///fixture", Ref: "stable", Commit: commit, SyncedAt: nowFunc().UTC(), SchemaVersion: 1, DkctlVersion: "dev", Files: files}
	if err := writeState(p, st); err != nil {
		t.Fatal(err)
	}
	return st
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
