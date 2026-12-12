// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package k9scfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	k9scmd "github.com/derailed/k9s/cmd"

	"github.com/ideyedi/dkctl/internal/catalog"
)

type fixture struct {
	std, ovr, k9s string
	cat           *catalog.ClusterCatalog
	standard      *catalog.Standard
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	return &fixture{
		std: filepath.Join(root, "standard", "k9s"),
		ovr: filepath.Join(root, "overrides", "k9s"),
		k9s: filepath.Join(root, "home", "k9s"),
		cat: &catalog.ClusterCatalog{Clusters: []catalog.Cluster{
			{Name: "alpha", Access: catalog.Access{
				RO: &catalog.ProfileRef{AWSProfile: "alpha-ro"},
				RW: &catalog.ProfileRef{AWSProfile: "alpha-rw"},
			}},
			{Name: "beta", Access: catalog.Access{
				RO: &catalog.ProfileRef{AWSProfile: "beta-ro"},
			}},
		}},
		standard: &catalog.Standard{K9s: catalog.StandardK9s{DefaultSkin: "std-skin", RWSkin: "danger"}},
	}
}

func (f *fixture) opts(goos string) RenderOptions {
	return RenderOptions{
		StandardK9sDir: f.std,
		OverridesDir:   f.ovr,
		K9sDir:         f.k9s,
		Catalog:        f.cat,
		Standard:       f.standard,
		GOOS:           goos,
	}
}

func (f *fixture) render(t *testing.T) *RenderResult {
	t.Helper()
	res, err := Render(f.opts("linux"))
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	return res
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink not available: %v", err)
	}
}

func get(doc map[string]any, keys ...string) any {
	var cur any = doc
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	return cur
}

func TestSanitizeFileName(t *testing.T) {
	cases := map[string]string{
		"plain":                   "plain",
		"a:b":                     "a-b",
		"a/b":                     "a-b",
		"arn:aws:eks:r:1:c/x":     "arn-aws-eks-r-1-c-x",
		"a::/b":                   "a-b",
		"trail:":                  "trail-",
		"dkctl-alpha":             "dkctl-alpha",
		"with.dot_and-dash":       "with.dot_and-dash",
		"multi//slash::colon/end": "multi-slash-colon-end",
	}
	for in, want := range cases {
		if got := SanitizeFileName(in); got != want {
			t.Errorf("SanitizeFileName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := ContextDir("a:b", "a:b-rw"); got != "clusters/dkctl-a-b/a-b-rw" {
		t.Errorf("ContextDir = %q", got)
	}
}

func TestRenderEmptyInputsWritesForcedConfig(t *testing.T) {
	f := newFixture(t)
	f.cat, f.standard = nil, nil
	res := f.render(t)
	if !slices.Equal(res.Written, []string{ConfigFile}) {
		t.Fatalf("Written = %v", res.Written)
	}
	doc := readDoc(t, filepath.Join(f.k9s, ConfigFile))
	assertForced(t, doc)
	if get(doc, "k9s", "ui", "skin") != nil {
		t.Errorf("unexpected skin without defaultSkin: %v", doc)
	}
	for _, name := range []string{HotkeysFile, AliasesFile, ViewsFile, PluginsFile, SkinsDir, ClustersDir} {
		if exists(filepath.Join(f.k9s, name)) {
			t.Errorf("%s should not exist", name)
		}
	}
	if n := ManagedCount(f.k9s); n != 1 {
		t.Errorf("ManagedCount = %d, want 1", n)
	}
}

func TestRenderGlobalDeepMerge(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, ConfigFile, `
k9s:
  refreshRate: 2
  skipLatestRevCheck: false
  imageScans:
    enable: true
  ui:
    headless: true
    logoless: false
  logger:
    tail: 100
`)
	write(t, f.ovr, ConfigFile, `
k9s:
  refreshRate: 5
  ui:
    logoless: true
  imageScans:
    enable: true
`)
	write(t, f.std, AliasesFile, `
aliases:
  dp: deployments
  sec: v1/secrets
`)
	write(t, f.ovr, AliasesFile, `
aliases:
  pp: v1/pods
`)
	write(t, f.std, HotkeysFile, `
hotKeys:
  shift-0:
    shortCut: Shift-0
    description: pods
    command: pods
    keepHistory: true
`)
	write(t, f.ovr, ViewsFile, `
views:
  v1/pods:
    columns: [AGE, NAME]
`)
	write(t, f.std, ViewsFile, `
views:
  v1/pods:
    columns: [NAME, IP, AGE]
  v1/services:
    columns: [NAME]
`)
	f.render(t)

	cfg := readDoc(t, filepath.Join(f.k9s, ConfigFile))
	assertForced(t, cfg)
	if get(cfg, "k9s", "refreshRate") != 5 {
		t.Errorf("override refreshRate lost: %v", cfg)
	}
	if get(cfg, "k9s", "ui", "headless") != true || get(cfg, "k9s", "ui", "logoless") != true {
		t.Errorf("ui not deep merged: %v", get(cfg, "k9s", "ui"))
	}
	if get(cfg, "k9s", "ui", "skin") != "std-skin" {
		t.Errorf("defaultSkin not applied: %v", get(cfg, "k9s", "ui"))
	}
	if get(cfg, "k9s", "logger", "tail") != 100 {
		t.Errorf("standard key lost: %v", cfg)
	}

	al := readDoc(t, filepath.Join(f.k9s, AliasesFile))
	want := map[string]any{"dp": "deployments", "sec": "v1/secrets", "pp": "v1/pods"}
	if !reflect.DeepEqual(al["aliases"], want) {
		t.Errorf("aliases = %v", al["aliases"])
	}
	views := readDoc(t, filepath.Join(f.k9s, ViewsFile))
	if !reflect.DeepEqual(get(views, "views", "v1/pods", "columns"), []any{"AGE", "NAME"}) {
		t.Errorf("list not replaced: %v", views)
	}
	if get(views, "views", "v1/services", "columns") == nil {
		t.Errorf("standard view lost: %v", views)
	}
	if !exists(filepath.Join(f.k9s, HotkeysFile)) {
		t.Error("hotkeys.yaml not written")
	}
}

func TestRenderDefaultSkinDoesNotOverrideUserSkin(t *testing.T) {
	f := newFixture(t)
	write(t, f.ovr, ConfigFile, "k9s:\n  ui:\n    skin: mine\n")
	f.render(t)
	cfg := readDoc(t, filepath.Join(f.k9s, ConfigFile))
	if get(cfg, "k9s", "ui", "skin") != "mine" {
		t.Errorf("skin = %v", get(cfg, "k9s", "ui", "skin"))
	}

	f2 := newFixture(t)
	write(t, f2.std, ConfigFile, "k9s:\n  ui:\n    skin: std-config-skin\n")
	f2.render(t)
	cfg = readDoc(t, filepath.Join(f2.k9s, ConfigFile))
	if get(cfg, "k9s", "ui", "skin") != "std-config-skin" {
		t.Errorf("skin = %v", get(cfg, "k9s", "ui", "skin"))
	}
}

func TestRenderForcedKeysWinOverOverrides(t *testing.T) {
	f := newFixture(t)
	write(t, f.ovr, ConfigFile, "k9s:\n  skipLatestRevCheck: false\n  imageScans:\n    enable: true\n    exclusions: {}\n")
	f.render(t)
	assertForced(t, readDoc(t, filepath.Join(f.k9s, ConfigFile)))
}

func TestRenderPlugins(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, "plugins/10-b.yaml", `
plugins:
  logs-b:
    shortCut: Shift-B
    description: b
    scopes: [pods]
    command: kubectl
    args: [logs, $NAME]
  mac-only:
    shortCut: Shift-M
    description: mac
    scopes: [pods]
    command: open
    x-dkctl-os: [darwin]
`)
	write(t, f.std, "plugins/02-a.yaml", `
plugins:
  logs-a:
    shortCut: Shift-A
    description: a
    scopes: [pods]
    command: kubectl
    args: [logs]
  not-windows:
    shortCut: Shift-N
    description: n
    scopes: [all]
    command: sh
    x-dkctl-os: [linux, darwin]
`)
	write(t, f.std, "plugins/README.md", "ignored\n")
	write(t, f.ovr, PluginsFile, `
plugins:
  logs-a:
    description: overridden
  mine:
    shortCut: Shift-Z
    description: mine
    scopes: [all]
    command: echo
`)

	for goos, wantNames := range map[string][]string{
		"linux":   {"logs-a", "logs-b", "mine", "not-windows"},
		"darwin":  {"logs-a", "logs-b", "mac-only", "mine", "not-windows"},
		"windows": {"logs-a", "logs-b", "mine"},
	} {
		if _, err := Render(f.opts(goos)); err != nil {
			t.Fatalf("%s: %v", goos, err)
		}
		bb, err := os.ReadFile(filepath.Join(f.k9s, PluginsFile))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(bb), OSKey) {
			t.Errorf("%s: %s left in output", goos, OSKey)
		}
		doc := readDoc(t, filepath.Join(f.k9s, PluginsFile))
		pl := doc["plugins"].(map[string]any)
		var names []string
		for k := range pl {
			names = append(names, k)
		}
		slices.Sort(names)
		if !slices.Equal(names, wantNames) {
			t.Errorf("%s: plugins = %v, want %v", goos, names, wantNames)
		}
		if get(doc, "plugins", "logs-a", "description") != "overridden" || get(doc, "plugins", "logs-a", "shortCut") != "Shift-A" {
			t.Errorf("%s: override not deep merged: %v", goos, pl["logs-a"])
		}
	}
}

func TestRenderPluginErrors(t *testing.T) {
	cases := map[string]func(f *fixture, t *testing.T){
		"duplicate across files": func(f *fixture, t *testing.T) {
			write(t, f.std, "plugins/a.yaml", "plugins:\n  same:\n    command: a\n")
			write(t, f.std, "plugins/b.yaml", "plugins:\n  same:\n    command: b\n")
		},
		"unknown os": func(f *fixture, t *testing.T) {
			write(t, f.std, "plugins/a.yaml", "plugins:\n  p:\n    command: a\n    x-dkctl-os: [plan9]\n")
		},
		"os not a list": func(f *fixture, t *testing.T) {
			write(t, f.std, "plugins/a.yaml", "plugins:\n  p:\n    command: a\n    x-dkctl-os: linux\n")
		},
		"unknown os in override": func(f *fixture, t *testing.T) {
			write(t, f.ovr, PluginsFile, "plugins:\n  p:\n    command: a\n    x-dkctl-os: [Linux]\n")
		},
		"extra top-level key": func(f *fixture, t *testing.T) {
			write(t, f.std, "plugins/a.yaml", "plugins: {}\nother: 1\n")
		},
		"plugins not a map": func(f *fixture, t *testing.T) {
			write(t, f.std, "plugins/a.yaml", "plugins: [a]\n")
		},
		"subdirectory in plugins": func(f *fixture, t *testing.T) {
			write(t, f.std, "plugins/sub/a.yaml", "plugins: {}\n")
		},
		"bad yaml": func(f *fixture, t *testing.T) {
			write(t, f.std, AliasesFile, "aliases: [\n")
		},
		"per-cluster unknown os": func(f *fixture, t *testing.T) {
			write(t, f.std, "clusters/alpha/plugins.yaml", "plugins:\n  p:\n    command: a\n    x-dkctl-os: [beos]\n")
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			setup(f, t)
			if _, err := Render(f.opts("linux")); err == nil {
				t.Fatal("expected error")
			}
			if exists(filepath.Join(f.k9s, ManifestFile)) {
				t.Error("manifest written despite error")
			}
		})
	}
}

func TestRenderSkins(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, "skins/std-skin.yaml", "k9s:\n  body:\n    fgColor: white\n")
	write(t, f.std, "skins/danger.yaml", "k9s:\n  body:\n    fgColor: red\n")
	write(t, f.ovr, "skins/danger.yaml", "k9s:\n  body:\n    fgColor: orange\n")
	write(t, f.ovr, "skins/mine.yml", "k9s:\n  body:\n    fgColor: green\n")
	f.render(t)
	for name, want := range map[string]string{"std-skin.yaml": "white", "danger.yaml": "orange", "mine.yml": "green"} {
		doc := readDoc(t, filepath.Join(f.k9s, SkinsDir, name))
		if got := get(doc, "k9s", "body", "fgColor"); got != want {
			t.Errorf("%s fgColor = %v, want %s", name, got, want)
		}
	}
}

func TestRenderPerContext(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, "clusters/alpha/hotkeys.yaml", "hotKeys:\n  shift-1:\n    shortCut: Shift-1\n    description: x\n    command: pods\n")
	write(t, f.std, "clusters/alpha/plugins.yaml", `
plugins:
  win:
    shortCut: Shift-W
    description: w
    scopes: [all]
    command: cmd
    x-dkctl-os: [windows]
  any:
    shortCut: Shift-Y
    description: y
    scopes: [all]
    command: echo
`)
	write(t, f.std, "clusters/beta/aliases.yaml", "aliases:\n  b: v1/pods\n")
	write(t, f.std, "clusters/unknown/aliases.yaml", "aliases:\n  u: v1/pods\n")
	f.render(t)

	for _, rel := range []string{
		"clusters/dkctl-alpha/alpha-ro/hotkeys.yaml",
		"clusters/dkctl-alpha/alpha-rw/hotkeys.yaml",
		"clusters/dkctl-alpha/alpha-ro/plugins.yaml",
		"clusters/dkctl-alpha/alpha-rw/plugins.yaml",
		"clusters/dkctl-beta/beta-ro/aliases.yaml",
	} {
		if !exists(filepath.Join(f.k9s, filepath.FromSlash(rel))) {
			t.Errorf("%s missing", rel)
		}
	}
	for _, rel := range []string{
		"clusters/dkctl-beta/beta-rw",
		"clusters/dkctl-unknown",
		"clusters/dkctl-alpha/alpha-ro/config.yaml",
	} {
		if exists(filepath.Join(f.k9s, filepath.FromSlash(rel))) {
			t.Errorf("%s should not exist", rel)
		}
	}
	pl := readDoc(t, filepath.Join(f.k9s, "clusters/dkctl-alpha/alpha-ro/plugins.yaml"))
	if get(pl, "plugins", "win") != nil || get(pl, "plugins", "any") == nil {
		t.Errorf("per-context plugins not filtered: %v", pl)
	}
}

func rwConfig(f *fixture) string {
	return filepath.Join(f.k9s, "clusters", "dkctl-alpha", "alpha-rw", ConfigFile)
}

func TestRenderRWSkinLifecycle(t *testing.T) {
	f := newFixture(t)
	f.render(t)
	doc := readDoc(t, rwConfig(f))
	if get(doc, "k9s", "skin") != "danger" {
		t.Fatalf("rw skin = %v", doc)
	}
	if exists(filepath.Join(f.k9s, "clusters", "dkctl-alpha", "alpha-ro", ConfigFile)) {
		t.Error("ro context config.yaml written")
	}

	// k9s adds its own keys; dkctl keeps them.
	write(t, f.k9s, "clusters/dkctl-alpha/alpha-rw/config.yaml",
		"k9s:\n  cluster: dkctl-alpha\n  skin: danger\n  namespace:\n    active: kube-system\n")
	res := f.render(t)
	if slices.Contains(res.Written, "clusters/dkctl-alpha/alpha-rw/config.yaml") {
		t.Error("unchanged rw config rewritten")
	}

	// rwSkin changes: only the skin is updated.
	f.standard.K9s.RWSkin = "danger2"
	f.render(t)
	doc = readDoc(t, rwConfig(f))
	if get(doc, "k9s", "skin") != "danger2" || get(doc, "k9s", "namespace", "active") != "kube-system" {
		t.Fatalf("rw config = %v", doc)
	}

	// rwSkin dropped: skin removed, other keys kept, file kept.
	f.standard.K9s.RWSkin = ""
	f.render(t)
	doc = readDoc(t, rwConfig(f))
	if get(doc, "k9s", "skin") != nil || get(doc, "k9s", "cluster") != "dkctl-alpha" {
		t.Fatalf("rw config = %v", doc)
	}
	m, _ := LoadManifest(f.k9s)
	if len(m.Partial) != 0 {
		t.Errorf("partial entries left: %v", m.Partial)
	}
}

func TestRenderRWSkinCreatedFileRemoved(t *testing.T) {
	f := newFixture(t)
	f.render(t)
	f.standard.K9s.RWSkin = ""
	res := f.render(t)
	if exists(rwConfig(f)) {
		t.Error("dkctl-created rw config.yaml not removed")
	}
	if !slices.Contains(res.Removed, "clusters/dkctl-alpha/alpha-rw/config.yaml") {
		t.Errorf("Removed = %v", res.Removed)
	}
}

func TestRenderRWSkinUserChangeKept(t *testing.T) {
	f := newFixture(t)
	f.render(t)
	write(t, f.k9s, "clusters/dkctl-alpha/alpha-rw/config.yaml", "k9s:\n  skin: my-own\n")
	f.standard.K9s.RWSkin = ""
	f.render(t)
	doc := readDoc(t, rwConfig(f))
	if get(doc, "k9s", "skin") != "my-own" {
		t.Errorf("user skin changed: %v", doc)
	}
}

func TestRenderRWSkinClusterLosesRW(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, "clusters/alpha/aliases.yaml", "aliases:\n  a: v1/pods\n")
	f.render(t)
	f.cat.Clusters[0].Access.RW = nil
	res := f.render(t)
	if exists(rwConfig(f)) {
		t.Error("rw config.yaml left")
	}
	if !slices.Contains(res.Removed, "clusters/dkctl-alpha/alpha-rw/aliases.yaml") {
		t.Errorf("Removed = %v", res.Removed)
	}
	if !exists(filepath.Join(f.k9s, "clusters/dkctl-alpha/alpha-ro/aliases.yaml")) {
		t.Error("ro aliases removed")
	}
}

func TestRenderIdempotent(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, AliasesFile, "aliases:\n  dp: deployments\n")
	write(t, f.std, "plugins/a.yaml", "plugins:\n  p:\n    shortCut: Shift-P\n    description: p\n    scopes: [all]\n    command: echo\n")
	write(t, f.std, "skins/std-skin.yaml", "k9s: {}\n")
	write(t, f.std, "clusters/alpha/hotkeys.yaml", "hotKeys: {}\n")
	first := f.render(t)
	if len(first.Written) == 0 {
		t.Fatal("nothing written")
	}
	mb1, _ := os.ReadFile(filepath.Join(f.k9s, ManifestFile))
	second := f.render(t)
	if len(second.Written) != 0 || len(second.Removed) != 0 || len(second.Warnings) != 0 {
		t.Errorf("second render not a no-op: %+v", second)
	}
	mb2, _ := os.ReadFile(filepath.Join(f.k9s, ManifestFile))
	if string(mb1) != string(mb2) {
		t.Error("manifest changed")
	}
}

func TestRenderRemovesStaleManagedFiles(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, AliasesFile, "aliases:\n  dp: deployments\n")
	write(t, f.std, "skins/old.yaml", "k9s: {}\n")
	f.render(t)
	// User files are never touched.
	write(t, f.k9s, "skins/user.yaml", "k9s: {}\n")
	write(t, f.k9s, "benchmarks.yaml", "x: 1\n")

	if err := os.Remove(filepath.Join(f.std, AliasesFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.std, "skins", "old.yaml")); err != nil {
		t.Fatal(err)
	}
	res := f.render(t)
	slices.Sort(res.Removed)
	if !slices.Equal(res.Removed, []string{AliasesFile, "skins/old.yaml"}) {
		t.Errorf("Removed = %v", res.Removed)
	}
	for _, rel := range []string{"skins/user.yaml", "benchmarks.yaml"} {
		if !exists(filepath.Join(f.k9s, filepath.FromSlash(rel))) {
			t.Errorf("user file %s removed", rel)
		}
	}
}

func TestRenderCorruptManifest(t *testing.T) {
	f := newFixture(t)
	write(t, f.k9s, ManifestFile, "{not json")
	res := f.render(t)
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "손상") {
		t.Errorf("Warnings = %v", res.Warnings)
	}
	m, warn := LoadManifest(f.k9s)
	if warn != "" || m.FormatVersion != ManifestFormatVersion || len(m.Files) != 1 {
		t.Errorf("manifest not rewritten: %+v %q", m, warn)
	}

	write(t, f.k9s, ManifestFile, `{"formatVersion": 99, "files": {}}`)
	if ManagedCount(f.k9s) != 0 {
		t.Error("ManagedCount of unknown version manifest != 0")
	}
	res = f.render(t)
	if len(res.Warnings) != 1 {
		t.Errorf("Warnings = %v", res.Warnings)
	}
}

func TestRenderUnsafeManifestEntriesNotDeleted(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(filepath.Dir(f.k9s), "outside.yaml")
	write(t, filepath.Dir(f.k9s), "outside.yaml", "keep\n")
	abs := outside
	if runtime.GOOS == "windows" {
		abs = filepath.ToSlash(outside)
	}
	m := Manifest{FormatVersion: ManifestFormatVersion, Files: map[string]ManagedFile{
		"../outside.yaml": {SHA256: "x"},
		abs:               {SHA256: "x"},
		"a/./b.yaml":      {SHA256: "x"},
		`a\b.yaml`:        {SHA256: "x"},
	}}
	mb, _ := json.Marshal(m)
	write(t, f.k9s, ManifestFile, string(mb))
	res := f.render(t)
	if len(res.Warnings) != 4 {
		t.Errorf("Warnings = %v", res.Warnings)
	}
	if len(res.Removed) != 0 {
		t.Errorf("Removed = %v", res.Removed)
	}
	if !exists(outside) {
		t.Fatal("file outside k9s dir deleted")
	}
}

func TestRenderManifestSymlinkNotFollowed(t *testing.T) {
	f := newFixture(t)
	victimDir := filepath.Join(filepath.Dir(f.k9s), "victim")
	write(t, victimDir, "aliases.yaml", "keep\n")
	symlinkOrSkip(t, victimDir, filepath.Join(f.k9s, "linked"))
	write(t, filepath.Dir(f.k9s), "victim2.yaml", "keep\n")
	symlinkOrSkip(t, filepath.Join(filepath.Dir(f.k9s), "victim2.yaml"), filepath.Join(f.k9s, "leaf.yaml"))
	m := Manifest{FormatVersion: ManifestFormatVersion, Files: map[string]ManagedFile{
		"linked/aliases.yaml": {SHA256: "x"},
		"leaf.yaml":           {SHA256: "x"},
	}}
	mb, _ := json.Marshal(m)
	write(t, f.k9s, ManifestFile, string(mb))
	res := f.render(t)
	if len(res.Warnings) != 2 || len(res.Removed) != 0 {
		t.Errorf("res = %+v", res)
	}
	if !exists(filepath.Join(victimDir, "aliases.yaml")) || !exists(filepath.Join(filepath.Dir(f.k9s), "victim2.yaml")) {
		t.Fatal("symlink target deleted")
	}
	if !exists(filepath.Join(f.k9s, "leaf.yaml")) {
		t.Error("symlink itself deleted")
	}
}

func TestRenderRejectsSymlinkInputs(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		f := newFixture(t)
		write(t, filepath.Dir(f.std), "elsewhere.yaml", "aliases: {}\n")
		symlinkOrSkip(t, filepath.Join(filepath.Dir(f.std), "elsewhere.yaml"), filepath.Join(f.std, AliasesFile))
		if _, err := Render(f.opts("linux")); err == nil {
			t.Fatal("expected error for symlinked input file")
		}
	})
	t.Run("in skins dir", func(t *testing.T) {
		f := newFixture(t)
		write(t, filepath.Dir(f.ovr), "s.yaml", "k9s: {}\n")
		symlinkOrSkip(t, filepath.Join(filepath.Dir(f.ovr), "s.yaml"), filepath.Join(f.ovr, SkinsDir, "s.yaml"))
		if _, err := Render(f.opts("linux")); err == nil {
			t.Fatal("expected error for symlinked skin")
		}
	})
	t.Run("dir", func(t *testing.T) {
		f := newFixture(t)
		write(t, filepath.Dir(f.std), "pl/a.yaml", "plugins: {}\n")
		symlinkOrSkip(t, filepath.Join(filepath.Dir(f.std), "pl"), filepath.Join(f.std, PluginsDir))
		if _, err := Render(f.opts("linux")); err == nil {
			t.Fatal("expected error for symlinked plugins dir")
		}
	})
}

func TestRenderRefusesSymlinkedTarget(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, AliasesFile, "aliases: {}\n")
	other := filepath.Join(filepath.Dir(f.k9s), "other.yaml")
	write(t, filepath.Dir(f.k9s), "other.yaml", "keep\n")
	symlinkOrSkip(t, other, filepath.Join(f.k9s, AliasesFile))
	if _, err := Render(f.opts("linux")); err == nil {
		t.Fatal("expected error writing through symlink")
	}
	bb, _ := os.ReadFile(other)
	if string(bb) != "keep\n" {
		t.Error("symlink target modified")
	}
}

func TestRenderFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	f := newFixture(t)
	write(t, f.std, AliasesFile, "aliases: {}\n")
	f.render(t)
	for _, rel := range []string{ConfigFile, AliasesFile, ManifestFile, "clusters/dkctl-alpha/alpha-rw/config.yaml"} {
		st, err := os.Stat(filepath.Join(f.k9s, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v", rel, st.Mode().Perm())
		}
	}
}

func TestRenderDeterministicOutput(t *testing.T) {
	render := func() string {
		f := newFixture(t)
		write(t, f.std, "plugins/a.yaml", "plugins:\n  z: {command: z}\n  a: {command: a}\n  m: {command: m, x-dkctl-os: [linux]}\n")
		write(t, f.std, AliasesFile, "aliases:\n  z: v1/pods\n  a: v1/pods\n")
		f.render(t)
		var b strings.Builder
		for _, rel := range []string{ConfigFile, PluginsFile, AliasesFile, ManifestFile} {
			bb, err := os.ReadFile(filepath.Join(f.k9s, rel))
			if err != nil {
				t.Fatal(err)
			}
			b.Write(bb)
		}
		return b.String()
	}
	if a, b := render(), render(); a != b {
		t.Errorf("non-deterministic output:\n%s\n---\n%s", a, b)
	}
}

func TestManagedCount(t *testing.T) {
	dir := t.TempDir()
	if ManagedCount(dir) != 0 {
		t.Error("missing manifest count != 0")
	}
	f := newFixture(t)
	write(t, f.std, AliasesFile, "aliases: {}\n")
	f.render(t)
	// config.yaml + aliases.yaml full, alpha-rw config.yaml partial.
	if n := ManagedCount(f.k9s); n != 3 {
		t.Errorf("ManagedCount = %d, want 3", n)
	}
}

func TestDeepMergeDoesNotMutateInputs(t *testing.T) {
	base := map[string]any{"a": map[string]any{"b": 1, "l": []any{1}}}
	over := map[string]any{"a": map[string]any{"c": 2}}
	out := DeepMerge(base, over)
	out["a"].(map[string]any)["b"] = 9
	out["a"].(map[string]any)["l"].([]any)[0] = 9
	if base["a"].(map[string]any)["b"] != 1 || base["a"].(map[string]any)["l"].([]any)[0] != 1 {
		t.Error("base mutated")
	}
	if _, ok := over["a"].(map[string]any)["b"]; ok {
		t.Error("over mutated")
	}
}

// TestRenderedFilesPassK9sSchemas renders a realistic standard and checks
// every output against the k9s JSON schemas (through the fork's
// ValidateConfig).
func TestRenderedFilesPassK9sSchemas(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, ConfigFile, `
k9s:
  refreshRate: 2
  ui:
    enableMouse: false
    headless: false
    logoless: true
  logger:
    tail: 200
    buffer: 5000
`)
	write(t, f.std, HotkeysFile, `
hotKeys:
  shift-0:
    shortCut: Shift-0
    description: Pods
    command: pods
    keepHistory: true
`)
	write(t, f.std, AliasesFile, "aliases:\n  dp: apps/v1/deployments\n")
	write(t, f.std, ViewsFile, "views:\n  v1/pods:\n    columns: [NAME, AGE]\n")
	write(t, f.std, "plugins/logs.yaml", `
plugins:
  stern:
    shortCut: Ctrl-L
    description: Logs
    scopes: [pods]
    command: kubectl
    background: false
    args: [logs, -f, $NAME, -n, $NAMESPACE, --context, $CONTEXT]
    x-dkctl-os: [linux, darwin, windows]
`)
	write(t, f.std, "skins/std-skin.yaml", "k9s:\n  body:\n    fgColor: dodgerblue\n    bgColor: black\n")
	write(t, f.std, "skins/danger.yaml", "k9s:\n  body:\n    fgColor: red\n    bgColor: black\n")
	write(t, f.std, "clusters/alpha/hotkeys.yaml", "hotKeys:\n  shift-1:\n    shortCut: Shift-1\n    description: Nodes\n    command: nodes\n")
	write(t, f.std, "clusters/alpha/aliases.yaml", "aliases:\n  n: v1/nodes\n")
	write(t, f.std, "clusters/alpha/plugins.yaml", "plugins:\n  hello:\n    shortCut: Shift-H\n    description: Hello\n    scopes: [all]\n    command: echo\n    args: [hi]\n")
	f.render(t)

	m, _ := LoadManifest(f.k9s)
	var rels []string
	for rel := range m.Files {
		rels = append(rels, rel)
	}
	for rel := range m.Partial {
		rels = append(rels, rel)
	}
	if len(rels) < 13 {
		t.Fatalf("too few outputs: %v", rels)
	}
	for _, rel := range rels {
		kind := ""
		base := filepath.Base(rel)
		switch {
		case strings.HasPrefix(rel, SkinsDir+"/"):
			kind = "skin"
		case strings.HasPrefix(rel, ClustersDir+"/") && base == ConfigFile:
			kind = "context"
		case base == ConfigFile:
			kind = "config"
		case base == HotkeysFile:
			kind = "hotkeys"
		case base == AliasesFile:
			kind = "aliases"
		case base == PluginsFile:
			kind = "plugins"
		case base == ViewsFile:
			kind = "views"
		default:
			t.Fatalf("unexpected output %s", rel)
		}
		bb, err := os.ReadFile(filepath.Join(f.k9s, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if err := k9scmd.ValidateConfig(kind, bb); err != nil {
			t.Errorf("%s (%s) fails k9s schema: %v\n%s", rel, kind, err, bb)
		}
	}
}

// caseInsensitive reports whether dir is on a case-insensitive file system
// (the default on macOS and Windows).
func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()
	write(t, dir, "CaseProbe", "x")
	defer func() { _ = os.Remove(filepath.Join(dir, "CaseProbe")) }()
	_, err := os.Stat(filepath.Join(dir, "caseprobe"))
	return err == nil
}

func TestRenderCaseOnlyRenameKeepsFile(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.k9s, 0o700); err != nil {
		t.Fatal(err)
	}
	if !caseInsensitive(t, f.k9s) {
		t.Skip("case-sensitive file system")
	}
	write(t, f.std, "skins/Dark.yaml", "k9s:\n  body:\n    fgColor: red\n")
	f.render(t)

	// The standard renames the skin, same content.
	if err := os.Rename(filepath.Join(f.std, "skins", "Dark.yaml"), filepath.Join(f.std, "skins", "tmp.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(f.std, "skins", "tmp.yaml"), filepath.Join(f.std, "skins", "dark.yaml")); err != nil {
		t.Fatal(err)
	}
	res := f.render(t)
	if len(res.Removed) != 0 {
		t.Errorf("Removed = %v", res.Removed)
	}
	if _, err := os.ReadFile(filepath.Join(f.k9s, "skins", "dark.yaml")); err != nil {
		t.Fatalf("skin deleted: %v", err)
	}
	m, _ := LoadManifest(f.k9s)
	if _, ok := m.Files["skins/dark.yaml"]; !ok || len(m.Files) != 2 {
		t.Errorf("manifest = %v", m.Files)
	}
}

func TestRenderCaseVariantOverrideRemovedKeepsStandard(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.k9s, 0o700); err != nil {
		t.Fatal(err)
	}
	if !caseInsensitive(t, f.k9s) {
		t.Skip("case-sensitive file system")
	}
	std := "k9s:\n  body:\n    fgColor: red\n"
	write(t, f.std, "skins/Dark.yaml", std)
	write(t, f.ovr, "skins/dark.yaml", "k9s:\n  body:\n    fgColor: orange\n")
	f.render(t)
	if err := os.Remove(filepath.Join(f.ovr, "skins", "dark.yaml")); err != nil {
		t.Fatal(err)
	}
	f.render(t)
	bb, err := os.ReadFile(filepath.Join(f.k9s, "skins", "Dark.yaml"))
	if err != nil {
		t.Fatalf("standard skin deleted: %v", err)
	}
	if string(bb) != std {
		t.Errorf("skin = %q", bb)
	}
}

func TestRenderCaseVariantPartialEntryNotUndone(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.k9s, 0o700); err != nil {
		t.Fatal(err)
	}
	if !caseInsensitive(t, f.k9s) {
		t.Skip("case-sensitive file system")
	}
	f.render(t)
	// The previous run recorded the rw config under another letter case.
	m, _ := LoadManifest(f.k9s)
	rel := "clusters/dkctl-alpha/alpha-rw/config.yaml"
	e, ok := m.Partial[rel]
	if !ok {
		t.Fatalf("partial = %v", m.Partial)
	}
	delete(m.Partial, rel)
	m.Partial["clusters/dkctl-alpha/ALPHA-rw/config.yaml"] = e
	mb, _ := json.Marshal(m)
	write(t, f.k9s, ManifestFile, string(mb))

	f.render(t)
	doc := readDoc(t, rwConfig(f))
	if get(doc, "k9s", "skin") != "danger" {
		t.Errorf("rw skin undone: %v", doc)
	}
}

// TestRenderFailedRunLeavesNoOrphans: a render that fails before it can
// record the new manifest must not leave files that a later render (the
// sync rollback re-apply with the old inputs) does not know about.
func TestRenderFailedRunLeavesNoOrphans(t *testing.T) {
	t.Run("partial target invalid", func(t *testing.T) {
		f := newFixture(t)
		f.standard.K9s.RWSkin = ""
		f.render(t)

		// New standard: a plugin and an rw skin, but the rw context
		// config.yaml is not a regular file.
		write(t, f.std, "plugins/a.yaml", "plugins:\n  p:\n    shortCut: Shift-P\n    description: p\n    scopes: [all]\n    command: echo\n")
		f.standard.K9s.RWSkin = "danger"
		if err := os.MkdirAll(rwConfig(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := Render(f.opts("linux")); err == nil {
			t.Fatal("expected error")
		}

		// Rollback: the old inputs again.
		if err := os.Remove(filepath.Join(f.std, "plugins", "a.yaml")); err != nil {
			t.Fatal(err)
		}
		f.standard.K9s.RWSkin = ""
		f.render(t)
		if exists(filepath.Join(f.k9s, PluginsFile)) {
			t.Error("plugins.yaml of the rejected standard left behind")
		}
	})

	t.Run("removal fails", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX permissions")
		}
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions")
		}
		f := newFixture(t)
		write(t, f.std, "skins/old.yaml", "k9s: {}\n")
		f.render(t)

		// New standard drops the skin and adds a plugin; removing the skin
		// fails.
		if err := os.Remove(filepath.Join(f.std, "skins", "old.yaml")); err != nil {
			t.Fatal(err)
		}
		write(t, f.std, "plugins/a.yaml", "plugins:\n  p:\n    shortCut: Shift-P\n    description: p\n    scopes: [all]\n    command: echo\n")
		skins := filepath.Join(f.k9s, SkinsDir)
		if err := os.Chmod(skins, 0o500); err != nil {
			t.Fatal(err)
		}
		_, err := Render(f.opts("linux"))
		if err := os.Chmod(skins, 0o700); err != nil {
			t.Fatal(err)
		}
		if err == nil {
			t.Fatal("expected error")
		}
		if !exists(filepath.Join(f.k9s, PluginsFile)) {
			t.Fatal("test setup: plugins.yaml not written before the failure")
		}
		m, _ := LoadManifest(f.k9s)
		if _, ok := m.Files[PluginsFile]; !ok {
			t.Errorf("manifest after failure lacks plugins.yaml: %v", m.Files)
		}

		// Rollback: the old inputs again.
		if err := os.Remove(filepath.Join(f.std, "plugins", "a.yaml")); err != nil {
			t.Fatal(err)
		}
		write(t, f.std, "skins/old.yaml", "k9s: {}\n")
		res := f.render(t)
		if exists(filepath.Join(f.k9s, PluginsFile)) {
			t.Errorf("plugins.yaml of the rejected standard left behind: %+v", res)
		}
		m, _ = LoadManifest(f.k9s)
		if _, ok := m.Files[PluginsFile]; ok {
			t.Errorf("manifest still lists plugins.yaml: %v", m.Files)
		}
	})
}
