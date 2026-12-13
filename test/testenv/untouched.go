// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package testenv

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// SampleUserKubeconfig is seeded as ~/.kube/config by SeedUserFiles. Its
// context "user-ctx" (cluster "user-cluster", user "user-user") is current;
// "user-ctx2" is a second context. The server address refuses connections
// (port 1) so nothing real is ever contacted.
const SampleUserKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: user-cluster
  cluster:
    server: https://127.0.0.1:1
    insecure-skip-tls-verify: true
users:
- name: user-user
  user:
    token: not-a-real-token
contexts:
- name: user-ctx
  context:
    cluster: user-cluster
    user: user-user
    namespace: default
- name: user-ctx2
  context:
    cluster: user-cluster
    user: user-user
    namespace: kube-system
current-context: user-ctx
preferences: {}
`

// SampleKuberc is a valid, empty kuberc preference.
const SampleKuberc = `apiVersion: kubectl.config.k8s.io/v1beta1
kind: Preference
`

// SampleAWSConfig and SampleAWSCredentials use AWS documentation example
// values only.
const SampleAWSConfig = `[default]
region = us-east-1

[profile sample-ro]
region = us-east-1
`

// SampleAWSCredentials holds the AWS documentation example key.
//
//nolint:gosec // AWS documentation example values, not real credentials
const SampleAWSCredentials = `[default]
aws_access_key_id = AKIAIOSFODNN7EXAMPLE
aws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
`

const sampleK9sConfig = "k9s:\n  # user k9s config sample (must never be modified by dkctl)\n  refreshRate: 2\n"

// K9sDefaultDirs returns the k9s default config/data/state/cache
// directories for the running OS (spec M2 table) under the test home.
func (e *Env) K9sDefaultDirs() []string {
	h := e.Home
	linux := []string{
		filepath.Join(h, ".config", "k9s"),
		filepath.Join(h, ".local", "share", "k9s"),
		filepath.Join(h, ".local", "state", "k9s"),
		filepath.Join(h, ".cache", "k9s"),
	}
	switch runtime.GOOS {
	case "darwin":
		return append(linux,
			filepath.Join(h, "Library", "Application Support", "k9s"),
			filepath.Join(h, "Library", "Caches", "k9s"),
		)
	case "windows":
		return []string{
			filepath.Join(e.LocalAppData, "k9s"),
			filepath.Join(e.AppData, "k9s"),
			filepath.Join(h, ".config", "k9s"),
			filepath.Join(e.LocalAppData, "cache", "k9s"),
		}
	}
	return linux
}

// SeedUserFiles writes sample user files (~/.kube/config, ~/.kube/kuberc,
// ~/.aws/config, ~/.aws/credentials and a config.yaml in the first k9s
// default directory) unless they already exist.
func (e *Env) SeedUserFiles() {
	e.t.Helper()
	seed := func(path, content string) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		WriteFile(e.t, path, content)
	}
	seed(e.UserKubeconfig, SampleUserKubeconfig)
	seed(e.Kuberc, SampleKuberc)
	seed(e.AWSConfig, SampleAWSConfig)
	seed(e.AWSCredentials, SampleAWSCredentials)
	seed(filepath.Join(e.K9sDefaultDirs()[0], "config.yaml"), sampleK9sConfig)
}

// WatchedRoots are the user locations dkctl must never write (spec 5.5.2):
// ~/.kube (config, kuberc, cache), ~/.aws, and the k9s default dirs.
func (e *Env) WatchedRoots() []string {
	roots := []string{filepath.Join(e.Home, ".kube"), filepath.Join(e.Home, ".aws")}
	roots = append(roots, e.K9sDefaultDirs()...)
	if e.AWSConfig != "" && !within(roots, e.AWSConfig) {
		roots = append(roots, e.AWSConfig)
	}
	if e.AWSCredentials != "" && !within(roots, e.AWSCredentials) {
		roots = append(roots, e.AWSCredentials)
	}
	return roots
}

func within(roots []string, p string) bool {
	for _, r := range roots {
		if p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

type fileState struct {
	dir   bool
	sum   string
	mtime time.Time
	mode  fs.FileMode
}

func snapshot(t *testing.T, roots []string) map[string]fileState {
	t.Helper()
	out := map[string]fileState{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			st := fileState{dir: d.IsDir(), mtime: info.ModTime(), mode: info.Mode()}
			if info.Mode().IsRegular() {
				b, err := os.ReadFile(path) //nolint:gosec // test snapshot of temp dirs
				if err != nil {
					return err
				}
				s := sha256.Sum256(b)
				st.sum = hex.EncodeToString(s[:])
			} else if info.Mode()&fs.ModeSymlink != 0 {
				target, _ := os.Readlink(path)
				st.sum = "link:" + target
			}
			out[path] = st
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatalf("snapshot %s: %v", root, err)
		}
	}
	return out
}

// AssertUntouched seeds the user files (SeedUserFiles), records the sha256,
// mtime and mode of everything under WatchedRoots, and registers a cleanup
// that fails the test if any watched file changed or any new file or
// directory appeared. Paths in exclude (files or directories, absolute)
// are ignored; use this only for writes of a kubectl command the test runs
// as the user (upstream behaviour, not dkctl's own writes): the D10
// exception (a user-file entry changed by the user's own `kubectl config`
// command, spec 9.4; exclude that kubeconfig only) and the kuberc written
// by the user's own `kubectl kuberc set` (exclude the kuberc only). Tests
// that do not run such a command must not exclude anything.
func (e *Env) AssertUntouched(exclude ...string) {
	e.t.Helper()
	e.SeedUserFiles()
	roots := e.WatchedRoots()
	before := snapshot(e.t, roots)
	t := e.t
	t.Cleanup(func() {
		after := snapshot(t, roots)
		var problems []string
		skip := func(p string) bool { return within(exclude, p) }
		for p, a := range after {
			if skip(p) {
				continue
			}
			b, ok := before[p]
			switch {
			case !ok:
				problems = append(problems, "created: "+p)
			case a.dir != b.dir || a.sum != b.sum || a.mode != b.mode:
				problems = append(problems, "modified: "+p)
			case !a.dir && !a.mtime.Equal(b.mtime):
				problems = append(problems, "touched (mtime): "+p)
			}
		}
		for p := range before {
			if skip(p) {
				continue
			}
			if _, ok := after[p]; !ok {
				problems = append(problems, "removed: "+p)
			}
		}
		if len(problems) > 0 {
			sort.Strings(problems)
			t.Errorf("user files must not be written by dkctl (spec 5.5.2/9.4):\n  %s", strings.Join(problems, "\n  "))
		}
	})
}

// String renders a fileState for debugging.
func (s fileState) String() string {
	return fmt.Sprintf("dir=%v sum=%s mode=%v mtime=%s", s.dir, s.sum, s.mode, s.mtime)
}
