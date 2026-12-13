// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package k9scfg

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const stdHotkeys = `
hotKeys:
  shift-0:
    shortCut: Shift-0
    description: pods
    command: pods
`

func warningsContain(res *RenderResult, subs ...string) bool {
	for _, w := range res.Warnings {
		ok := true
		for _, s := range subs {
			if !strings.Contains(w, s) {
				ok = false
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestRenderInvalidOverrideFallsBackToStandard(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, HotkeysFile, stdHotkeys)
	write(t, f.ovr, HotkeysFile, "hotKeys: a string\n")
	res := f.render(t)
	ovFile := filepath.Join(f.ovr, HotkeysFile)
	if !warningsContain(res, "k9s 스키마 검증 실패", ovFile) {
		t.Fatalf("no schema warning naming %s: %q", ovFile, res.Warnings)
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "\n") {
			t.Errorf("warning spans lines: %q", w)
		}
	}
	doc := readDoc(t, filepath.Join(f.k9s, HotkeysFile))
	if get(doc, "hotKeys", "shift-0", "command") != "pods" {
		t.Fatalf("standard hotkeys lost: %v", doc)
	}
}

func TestRenderInvalidOverrideWithoutStandardIsSkipped(t *testing.T) {
	f := newFixture(t)
	write(t, f.ovr, AliasesFile, "aliases: [pp]\n")
	res := f.render(t)
	if !warningsContain(res, "k9s 스키마 검증 실패", filepath.Join(f.ovr, AliasesFile)) {
		t.Fatalf("warnings: %q", res.Warnings)
	}
	if exists(filepath.Join(f.k9s, AliasesFile)) {
		t.Fatal("invalid override-only aliases.yaml written")
	}
}

func TestRenderInvalidConfigOverrideKeepsForcedKeys(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, ConfigFile, "k9s:\n  refreshRate: 2\n")
	write(t, f.ovr, ConfigFile, "k9s:\n  refreshRate: fast\n")
	res := f.render(t)
	if !warningsContain(res, filepath.Join(f.ovr, ConfigFile)) {
		t.Fatalf("warnings: %q", res.Warnings)
	}
	cfg := readDoc(t, filepath.Join(f.k9s, ConfigFile))
	assertForced(t, cfg)
	if get(cfg, "k9s", "refreshRate") != 2 {
		t.Fatalf("standard refreshRate not kept: %v", cfg)
	}
}

func TestRenderUnknownOverrideTopKeyWarns(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, HotkeysFile, stdHotkeys)
	write(t, f.ovr, HotkeysFile, "hotkeys:\n  shift-1:\n    shortCut: Shift-1\n    description: x\n    command: svc\n")
	res := f.render(t)
	if !warningsContain(res, `최상위 키가 있습니다: "hotkeys"`, `올바른 최상위 키: "hotKeys"`, filepath.Join(f.ovr, HotkeysFile)) {
		t.Fatalf("no unknown-key warning: %q", res.Warnings)
	}
}

func TestRenderValidOverrideHasNoWarnings(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, HotkeysFile, stdHotkeys)
	write(t, f.ovr, HotkeysFile, "hotKeys:\n  shift-1:\n    shortCut: Shift-1\n    description: x\n    command: svc\n")
	write(t, f.ovr, ConfigFile, "k9s:\n  refreshRate: 5\n")
	res := f.render(t)
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %q", res.Warnings)
	}
	doc := readDoc(t, filepath.Join(f.k9s, HotkeysFile))
	if get(doc, "hotKeys", "shift-1", "command") != "svc" || get(doc, "hotKeys", "shift-0", "command") != "pods" {
		t.Fatalf("hotkeys not merged: %v", doc)
	}
}

func TestRenderInvalidPluginOverrideFallsBack(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, "plugins/a.yaml", `
plugins:
  logs-a:
    shortCut: Shift-A
    description: a
    scopes: [pods]
    command: kubectl
    args: [logs]
`)
	write(t, f.ovr, PluginsFile, "plugins:\n  mine:\n    description: no command\n")
	res := f.render(t)
	if !warningsContain(res, filepath.Join(f.ovr, PluginsFile)) {
		t.Fatalf("warnings: %q", res.Warnings)
	}
	doc := readDoc(t, filepath.Join(f.k9s, PluginsFile))
	if get(doc, "plugins", "mine") != nil || get(doc, "plugins", "logs-a", "command") != "kubectl" {
		t.Fatalf("plugins = %v", doc)
	}
}

func TestRenderInvalidSkinOverrideKeepsStandardSkin(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, "skins/danger.yaml", "k9s:\n  body:\n    fgColor: red\n")
	write(t, f.ovr, "skins/danger.yaml", "k9s:\n  body: red\n")
	res := f.render(t)
	if !warningsContain(res, filepath.Join(f.ovr, SkinsDir, "danger.yaml")) {
		t.Fatalf("warnings: %q", res.Warnings)
	}
	doc := readDoc(t, filepath.Join(f.k9s, SkinsDir, "danger.yaml"))
	if get(doc, "k9s", "body", "fgColor") != "red" {
		t.Fatalf("skin = %v", doc)
	}
}

func TestRenderSymlinkedTargetMessage(t *testing.T) {
	f := newFixture(t)
	write(t, f.std, AliasesFile, "aliases: {}\n")
	other := filepath.Join(filepath.Dir(f.k9s), "other.yaml")
	write(t, filepath.Dir(f.k9s), "other.yaml", "keep\n")
	link := filepath.Join(f.k9s, AliasesFile)
	symlinkOrSkip(t, other, link)
	_, err := Render(f.opts("linux"))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"심볼릭 링크에는 쓸 수 없습니다: " + strconv.Quote(link), "지우고 'dkctl config apply'를 실행하세요"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestEnsureForcedConfigParseErrorHint(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, ConfigFile, "k9s: [\n")
	err := EnsureForcedConfig(dir)
	if err == nil || !strings.Contains(err.Error(), "'dkctl config apply'로 다시 만들") {
		t.Fatalf("got %v", err)
	}
}

func TestEnsureForcedConfigWriteErrorNamesDir(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs Unix permissions as non-root")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	err := EnsureForcedConfig(dir)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "k9s 설정 디렉터리 "+dir+"에 쓸 수 없습니다") || strings.Contains(msg, ".tmp-") {
		t.Fatalf("got %q", msg)
	}
}
