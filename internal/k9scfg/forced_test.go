// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package k9scfg

import (
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

// readDoc parses a rendered file the way k9s does (yaml.v3).
func readDoc(t *testing.T, path string) map[string]any {
	t.Helper()
	bb, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if err := yaml.Unmarshal(bb, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func assertForced(t *testing.T, doc map[string]any) {
	t.Helper()
	k := doc["k9s"].(map[string]any)
	if k["skipLatestRevCheck"] != true {
		t.Fatalf("skipLatestRevCheck=%v", k["skipLatestRevCheck"])
	}
	if k["imageScans"].(map[string]any)["enable"] != false {
		t.Fatalf("imageScans=%v", k["imageScans"])
	}
}

func TestEnsureForcedConfigCreates(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "k9s")
	if err := EnsureForcedConfig(dir); err != nil {
		t.Fatal(err)
	}
	assertForced(t, readDoc(t, filepath.Join(dir, ConfigFile)))
}

func TestEnsureForcedConfigOverridesAndPreserves(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ConfigFile)
	in := "k9s:\n  refreshRate: 5\n  skipLatestRevCheck: false\n  imageScans:\n    enable: true\n    exclusions:\n      namespaces: [kube-system]\n  ui:\n    skin: x\n"
	if err := os.WriteFile(p, []byte(in), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureForcedConfig(dir); err != nil {
		t.Fatal(err)
	}
	doc := readDoc(t, p)
	assertForced(t, doc)
	k := doc["k9s"].(map[string]any)
	if k["refreshRate"] != 5 || k["ui"].(map[string]any)["skin"] != "x" {
		t.Fatalf("other keys lost: %v", k)
	}
	if k["imageScans"].(map[string]any)["exclusions"] == nil {
		t.Fatal("exclusions lost")
	}
}

func TestEnsureForcedConfigNoRewriteWhenCompliant(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ConfigFile)
	in := "# keep me\nk9s:\n  skipLatestRevCheck: true\n  imageScans:\n    enable: false\n"
	if err := os.WriteFile(p, []byte(in), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureForcedConfig(dir); err != nil {
		t.Fatal(err)
	}
	bb, _ := os.ReadFile(p)
	if string(bb) != in {
		t.Fatalf("rewritten:\n%s", bb)
	}
}
