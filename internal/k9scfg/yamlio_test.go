// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package k9scfg

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	k9scmd "github.com/derailed/k9s/cmd"
	"go.yaml.in/yaml/v3"
)

// tricky holds YAML 1.1 booleans and number spellings that a YAML 1.1
// parser rewrites (no -> false, 0755 -> 493, 1e3 -> 1000).
const tricky = `
aliases:
  no: v1/nodes
  y: v1/pods
  on: v1/namespaces
  "0755": v1/secrets
  1e3: v1/services
list: [no, y, on, off, yes, 0755, 1e3, 1.10, 0x1F, 010, "0755", True, 2001-12-14, '1e3']
scalars:
  mode: 0755
  big: 1e3
  ver: 1.10
  flag: true
  empty: ~
  bin: !!binary aGk=
anchors:
  base: &base {a: no, b: 0755}
  derived:
    <<: *base
    b: y
  ref: *base
`

func TestParseMarshalRoundTripKeepsYAML12Meaning(t *testing.T) {
	doc, err := parseMap([]byte(tricky))
	if err != nil {
		t.Fatal(err)
	}
	out, err := marshal(doc)
	if err != nil {
		t.Fatal(err)
	}

	// Same value for k9s (yaml.v3 into interface{}), except that merge keys
	// are expanded and mapping keys become strings in the output.
	var want, got any
	expanded := strings.Replace(tricky, "<<: *base\n    b: y", "a: no\n    b: y", 1)
	expanded = strings.Replace(expanded, "  1e3: v1/services", `  "1e3": v1/services`, 1)
	if err := yaml.Unmarshal([]byte(expanded), &want); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(out, &got); err != nil {
		t.Fatalf("output does not parse: %v\n%s", err, out)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip changed values:\n got %#v\nwant %#v\n%s", got, want, out)
	}

	// Same strings for k9s fields typed as string (aliases, args, scopes).
	var typed struct {
		Aliases map[string]string `yaml:"aliases"`
		List    []string          `yaml:"list"`
	}
	if err := yaml.Unmarshal(out, &typed); err != nil {
		t.Fatalf("typed decode: %v\n%s", err, out)
	}
	wantAliases := map[string]string{"no": "v1/nodes", "y": "v1/pods", "on": "v1/namespaces", "0755": "v1/secrets", "1e3": "v1/services"}
	if !reflect.DeepEqual(typed.Aliases, wantAliases) {
		t.Errorf("aliases = %v, want %v", typed.Aliases, wantAliases)
	}
	wantList := []string{"no", "y", "on", "off", "yes", "0755", "1e3", "1.10", "0x1F", "010", "0755", "true", "2001-12-14", "1e3"}
	if !slices.Equal(typed.List, wantList) {
		t.Errorf("list = %v, want %v", typed.List, wantList)
	}

	// Literals are written back verbatim.
	for _, s := range []string{"mode: 0755", "big: 1e3", "ver: 1.10", "- 0x1F", "- 010", `"no": v1/nodes`, "!!binary aGk="} {
		if !strings.Contains(string(out), s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}

	// Stable.
	doc2, err := parseMap(out)
	if err != nil {
		t.Fatal(err)
	}
	out2, err := marshal(doc2)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(out2) {
		t.Errorf("second round trip differs:\n%s\n---\n%s", out, out2)
	}
}

func TestParseMapErrors(t *testing.T) {
	for name, in := range map[string]string{
		"not a map":      "- a\n- b\n",
		"scalar root":    "hello\n",
		"duplicate key":  "a: 1\na: 2\n",
		"bad yaml":       "a: [\n",
		"unknown anchor": "a: *nope\n",
		"complex key":    "? [a, b]\n: c\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseMap([]byte(in)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	for _, in := range []string{"", "  \n", "---\n", "~\n", "# only a comment\n"} {
		doc, err := parseMap([]byte(in))
		if err != nil || len(doc) != 0 {
			t.Errorf("parseMap(%q) = %v, %v", in, doc, err)
		}
	}
}

// TestRenderKeepsYAML12Scalars renders k9s files whose values a YAML 1.1
// round trip would corrupt and checks what k9s reads back.
func TestRenderKeepsYAML12Scalars(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, AliasesFile, "aliases:\n  no: v1/nodes\n  dp: apps/v1/deployments\n")
	write(t, f.ovr, AliasesFile, "aliases:\n  on: v1/namespaces\n")
	write(t, f.std, HotkeysFile, "hotKeys:\n  n:\n    shortCut: n\n    description: Nodes\n    command: no\n")
	write(t, f.std, "plugins/a.yaml", `
plugins:
  chmod:
    shortCut: y
    description: chmod
    scopes: [no, po]
    command: kubectl
    args: [get, on, 0755, 1e3]
`)
	write(t, f.std, "clusters/alpha/aliases.yaml", "aliases:\n  y: v1/pods\n")
	write(t, f.std, ConfigFile, "k9s:\n  refreshRate: 2\n  shellPod:\n    image: busybox:1.10\n    namespace: no\n    limits:\n      cpu: 100m\n      memory: 100Mi\n")
	f.render(t)

	read := func(rel string, v any) string {
		t.Helper()
		bb, err := os.ReadFile(filepath.Join(f.k9s, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(bb, v); err != nil {
			t.Fatalf("%s: %v\n%s", rel, err, bb)
		}
		return string(bb)
	}

	var al struct {
		Aliases map[string]string `yaml:"aliases"`
	}
	read(AliasesFile, &al)
	if !reflect.DeepEqual(al.Aliases, map[string]string{"no": "v1/nodes", "dp": "apps/v1/deployments", "on": "v1/namespaces"}) {
		t.Errorf("aliases = %v", al.Aliases)
	}

	var hk struct {
		HotKeys map[string]struct {
			ShortCut string `yaml:"shortCut"`
			Command  string `yaml:"command"`
		} `yaml:"hotKeys"`
	}
	read(HotkeysFile, &hk)
	if h := hk.HotKeys["n"]; h.ShortCut != "n" || h.Command != "no" {
		t.Errorf("hotkey = %+v", h)
	}

	var pl struct {
		Plugins map[string]struct {
			ShortCut string   `yaml:"shortCut"`
			Scopes   []string `yaml:"scopes"`
			Args     []string `yaml:"args"`
		} `yaml:"plugins"`
	}
	raw := read(PluginsFile, &pl)
	p := pl.Plugins["chmod"]
	if p.ShortCut != "y" || !slices.Equal(p.Scopes, []string{"no", "po"}) || !slices.Equal(p.Args, []string{"get", "on", "0755", "1e3"}) {
		t.Errorf("plugin = %+v\n%s", p, raw)
	}

	var ctx struct {
		Aliases map[string]string `yaml:"aliases"`
	}
	read("clusters/dkctl-alpha/alpha-ro/aliases.yaml", &ctx)
	if ctx.Aliases["y"] != "v1/pods" {
		t.Errorf("context aliases = %v", ctx.Aliases)
	}

	var cfg struct {
		K9s struct {
			ShellPod struct {
				Image     string `yaml:"image"`
				Namespace string `yaml:"namespace"`
			} `yaml:"shellPod"`
		} `yaml:"k9s"`
	}
	read(ConfigFile, &cfg)
	if cfg.K9s.ShellPod.Image != "busybox:1.10" || cfg.K9s.ShellPod.Namespace != "no" {
		t.Errorf("shellPod = %+v", cfg.K9s.ShellPod)
	}

	for kind, rel := range map[string]string{"aliases": AliasesFile, "hotkeys": HotkeysFile, "config": ConfigFile} {
		bb, _ := os.ReadFile(filepath.Join(f.k9s, rel))
		if err := k9scmd.ValidateConfig(kind, bb); err != nil {
			t.Errorf("%s fails k9s schema: %v\n%s", rel, err, bb)
		}
	}
}

func TestEnsureForcedConfigKeepsYAML12Scalars(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ConfigFile)
	in := "k9s:\n  refreshRate: 2\n  shellPod:\n    namespace: no\n    labels:\n      mode: 0755\n      on: y\n      n: 1e3\n"
	if err := os.WriteFile(p, []byte(in), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureForcedConfig(dir); err != nil {
		t.Fatal(err)
	}
	bb, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		K9s struct {
			ShellPod struct {
				Namespace string            `yaml:"namespace"`
				Labels    map[string]string `yaml:"labels"`
			} `yaml:"shellPod"`
		} `yaml:"k9s"`
	}
	if err := yaml.Unmarshal(bb, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.K9s.ShellPod.Namespace != "no" || !reflect.DeepEqual(cfg.K9s.ShellPod.Labels, map[string]string{"mode": "0755", "on": "y", "n": "1e3"}) {
		t.Errorf("shellPod = %+v\n%s", cfg.K9s.ShellPod, bb)
	}
	assertForced(t, readDoc(t, p))
}
