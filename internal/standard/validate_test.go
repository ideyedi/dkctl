// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stageFixture copies the fixture to a temp dir, applies mutate and
// validates it.
func stageFixture(t *testing.T, version string, mutate func(dir string)) (*validation, error) {
	t.Helper()
	dir := t.TempDir()
	copyTree(t, fixtureDir(t), dir)
	if mutate != nil {
		mutate(dir)
	}
	files, err := buildManifest(dir)
	if err != nil {
		return nil, err
	}
	return validateTree(dir, files, version), nil
}

func TestValidateFixture(t *testing.T) {
	t.Setenv("DKCTL_EXTRA_ENDPOINT_HOSTS", "")
	v, err := stageFixture(t, "0.5.0", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Problems) > 0 {
		t.Fatalf("fixture must validate: %v", v.Problems)
	}
	if v.Catalog == nil || len(v.Catalog.Clusters) != 2 || v.Standard == nil {
		t.Fatalf("parsed: %+v", v)
	}
	// linux-only.yaml has x-dkctl-os, common.yaml uses kubectl: no warnings.
	for _, w := range v.Warnings {
		if strings.Contains(w, "x-dkctl-os") {
			t.Errorf("unexpected warning: %s", w)
		}
	}
}

func TestValidateDevVersionWarns(t *testing.T) {
	v, err := stageFixture(t, "dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Problems) > 0 || len(v.Warnings) == 0 {
		t.Fatalf("dev: problems %v warnings %v", v.Problems, v.Warnings)
	}
}

func TestValidateFailures(t *testing.T) {
	t.Setenv("DKCTL_EXTRA_ENDPOINT_HOSTS", "")
	edit := func(rel string, f func(string) string) func(string) {
		return func(dir string) {
			p := filepath.Join(dir, filepath.FromSlash(rel))
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(f(string(data))), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	put := func(rel, content string) func(string) {
		return func(dir string) { writeFile(t, filepath.Join(dir, filepath.FromSlash(rel)), content) }
	}
	cases := map[string]struct {
		mutate func(string)
		want   string
	}{
		"unknown catalog field": {edit("clusters.yaml", func(s string) string {
			return strings.Replace(s, "    region: us-west-2", "    region: us-west-2\n    bogus: 1", 1)
		}), "clusters.yaml"},
		"duplicate cluster": {edit("clusters.yaml", func(s string) string { return strings.Replace(s, "name: beta", "name: alpha", 1) }), "clusters.yaml"},
		"endpoint not allowed": {edit("clusters.yaml", func(s string) string {
			return strings.Replace(s, "https://0123456789ABCDEF0123456789ABCDEF.gr7.us-east-1.eks.amazonaws.com", "https://evil.example.com", 1)
		}), "clusters.yaml"},
		"min version":        {edit("dkctl.yaml", func(s string) string { return strings.Replace(s, "0.1.0", "99.0.0", 1) }), "dkctl.yaml"},
		"schema version":     {edit("dkctl.yaml", func(s string) string { return strings.Replace(s, "schemaVersion: 1", "schemaVersion: 2", 1) }), "dkctl.yaml"},
		"missing dkctl.yaml": {func(dir string) { _ = os.Remove(filepath.Join(dir, "dkctl.yaml")) }, "dkctl.yaml"},
		"missing skin":       {func(dir string) { _ = os.Remove(filepath.Join(dir, "k9s", "skins", "dkctl-rw.yaml")) }, "dkctl-rw"},
		"broken yaml":        {put("k9s/hotkeys.yaml", "hotKeys: [\n  - : :\n"), "k9s/hotkeys.yaml"},
		"wrong top key":      {put("k9s/aliases.yaml", "alias:\n  x: v1/pods\n"), "k9s/aliases.yaml"},
		"duplicate key":      {put("k9s/aliases.yaml", "aliases:\n  x: v1/pods\n  x: v1/nodes\n"), "k9s/aliases.yaml"},
		"duplicate plugin": {put("k9s/plugins/zz.yaml", "plugins:\n  pod-describe:\n    shortCut: Shift-Z\n    description: dup\n    scopes: [pods]\n    command: kubectl\n"),
			"중복"},
		"unknown os": {put("k9s/plugins/zz.yaml", "plugins:\n  x:\n    shortCut: Shift-Z\n    description: x\n    scopes: [pods]\n    command: bash\n    x-dkctl-os: [plan9]\n"),
			"plan9"},
		"k9s schema": {put("k9s/plugins/zz.yaml", "plugins:\n  x:\n    shortCut: Shift-Z\n    description: x\n    command: kubectl\n"),
			"k9s 스키마"},
		"config schema": {put("k9s/config.yaml", "k9s:\n  notAKey: true\n"), "k9s/config.yaml"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			v, err := stageFixture(t, "0.5.0", c.mutate)
			if err != nil {
				t.Fatal(err)
			}
			if len(v.Problems) == 0 {
				t.Fatalf("expected a problem mentioning %q", c.want)
			}
			if !strings.Contains(strings.Join(v.Problems, "\n"), c.want) {
				t.Errorf("problems %v do not mention %q", v.Problems, c.want)
			}
		})
	}
}

func TestValidateWarnsShellPluginWithoutOS(t *testing.T) {
	v, err := stageFixture(t, "0.5.0", func(dir string) {
		writeFile(t, filepath.Join(dir, "k9s", "plugins", "zz.yaml"),
			"plugins:\n  sh:\n    shortCut: Shift-Z\n    description: x\n    scopes: [pods]\n    command: bash\n")
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Problems) > 0 {
		t.Fatal(v.Problems)
	}
	if !strings.Contains(strings.Join(v.Warnings, "\n"), "x-dkctl-os") {
		t.Errorf("warnings: %v", v.Warnings)
	}
}

// A plugin without command gets the schema error only, not the
// x-dkctl-os warning about a non-kubectl command.
func TestValidateNoOSWarningWithoutCommand(t *testing.T) {
	v, err := stageFixture(t, "0.5.0", func(dir string) {
		writeFile(t, filepath.Join(dir, "k9s", "plugins", "zz.yaml"),
			"plugins:\n  p1:\n    shortCut: Shift-Z\n    scopes: [pods]\n")
	})
	if err != nil {
		t.Fatal(err)
	}
	if w := strings.Join(v.Warnings, "\n"); strings.Contains(w, "x-dkctl-os") {
		t.Errorf("warnings: %v", v.Warnings)
	}
	if p := strings.Join(v.Problems, "\n"); !strings.Contains(p, "plugins.p1.command: 필수 항목이 없습니다") {
		t.Errorf("problems: %v", v.Problems)
	}
}

func TestManifestPathSafety(t *testing.T) {
	dir := t.TempDir()
	copyTree(t, fixtureDir(t), dir)
	secret := filepath.Join(t.TempDir(), "id_rsa")
	writeFile(t, secret, "not a key")
	if err := os.Symlink(secret, filepath.Join(dir, "k9s", "skins", "x.yaml")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	_, err := buildManifest(dir)
	var ue *UnsafePathError
	if !errors.As(err, &ue) || !strings.Contains(ue.Error(), "k9s/skins/x.yaml") {
		t.Fatalf("symlink not rejected: %v", err)
	}
}

func TestManifestSkipsGitOnlyWhenAsked(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.yaml"), "a: 1\n")
	writeFile(t, filepath.Join(dir, ".git", "HEAD"), "ref: x\n")
	m, err := walkManifest(dir, true)
	if err != nil || len(m) != 1 || m["a.yaml"] == "" {
		t.Fatalf("skipGit: %v %v", m, err)
	}
	m, err = walkManifest(dir, false)
	if err != nil || len(m) != 2 {
		t.Fatalf("no skip: %v %v", m, err)
	}
}

func TestLocalRel(t *testing.T) {
	for _, ok := range []string{"a", "a/b.yaml", "clusters/x/y.yaml"} {
		if !localRel(filepath.FromSlash(ok)) {
			t.Errorf("%s must be local", ok)
		}
	}
	for _, bad := range []string{"", "..", "../x", "a/../../x", "/etc/passwd"} {
		if localRel(filepath.FromSlash(bad)) {
			t.Errorf("%s must not be local", bad)
		}
	}
}

func TestCompareManifests(t *testing.T) {
	d := compareManifests(map[string]string{"a": "1", "b": "2", "c": "3"}, map[string]string{"a": "1", "b": "x", "d": "4"})
	if strings.Join(d.Added, ",") != "d" || strings.Join(d.Removed, ",") != "c" || strings.Join(d.Changed, ",") != "b" {
		t.Errorf("%+v", d)
	}
	if !compareManifests(map[string]string{"a": "1"}, map[string]string{"a": "1"}).empty() {
		t.Error("equal manifests must be empty")
	}
}

// k9s reads its files with YAML 1.2 rules, so values that YAML 1.1 turns
// into booleans or octal numbers must validate as the strings k9s sees.
func TestValidateUsesK9sYAMLRules(t *testing.T) {
	v, err := stageFixture(t, "0.5.0", func(dir string) {
		writeFile(t, filepath.Join(dir, "k9s", "plugins", "zz.yaml"),
			"plugins:\n  yes-plugin:\n    shortCut: y\n    description: x\n    scopes: [no, po]\n    command: kubectl\n    args: [get, on, 0755]\n")
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Problems) > 0 {
		t.Fatal(v.Problems)
	}
}
