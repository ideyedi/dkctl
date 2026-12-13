// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package k9scfg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	k9scmd "github.com/derailed/k9s/cmd"

	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
)

// File names inside the standard repository k9s/ directory and the
// rendered K9S_CONFIG_DIR.
const (
	HotkeysFile = "hotkeys.yaml"
	AliasesFile = "aliases.yaml"
	ViewsFile   = "views.yaml"
	PluginsFile = "plugins.yaml"
	PluginsDir  = "plugins"
	SkinsDir    = "skins"
	ClustersDir = "clusters"

	// ManifestFile records the files dkctl manages inside K9S_CONFIG_DIR.
	ManifestFile = ".dkctl-managed.json"
	// ManifestFormatVersion is the current manifest format.
	ManifestFormatVersion = 1

	// OSKey is the dkctl-only plugin key that restricts a plugin to some OSes.
	OSKey = "x-dkctl-os"

	// contextSkinKey is the per-context skin key path in
	// clusters/<cluster>/<context>/config.yaml.
	contextSkinKey = "k9s.skin"
)

// KnownOS are the values allowed in x-dkctl-os.
var KnownOS = []string{"linux", "darwin", "windows"}

// globalFiles are merged standard+override (maps deep-merged, lists replaced).
var globalFiles = []string{ConfigFile, HotkeysFile, AliasesFile, ViewsFile}

// contextFiles are copied from k9s/clusters/<cluster>/ into each of the
// cluster's context directories.
var contextFiles = []string{HotkeysFile, AliasesFile, PluginsFile}

// RenderOptions are the inputs of Render.
type RenderOptions struct {
	// StandardK9sDir is <standard current>/k9s. It may not exist.
	StandardK9sDir string
	// OverridesDir is ~/.dkctl/overrides/k9s. It may not exist.
	OverridesDir string
	// K9sDir is the target K9S_CONFIG_DIR.
	K9sDir string
	// Catalog lists the clusters (per-context directories).
	Catalog *catalog.ClusterCatalog
	// Standard carries k9s.defaultSkin and k9s.rwSkin.
	Standard *catalog.Standard
	// GOOS selects plugins by x-dkctl-os (default runtime.GOOS).
	GOOS string
}

// RenderResult reports what Render changed. Paths are relative to K9sDir
// with forward slashes.
type RenderResult struct {
	Written  []string
	Removed  []string
	Warnings []string
}

// Manifest is .dkctl-managed.json.
type Manifest struct {
	FormatVersion int                     `json:"formatVersion"`
	Files         map[string]ManagedFile  `json:"files"`
	Partial       map[string]PartialEntry `json:"partial,omitempty"`
}

// ManagedFile is a fully managed file.
type ManagedFile struct {
	SHA256 string `json:"sha256"`
}

// PartialEntry is a file of which dkctl manages a single key.
type PartialEntry struct {
	// Key is the dotted key path (k9s.skin).
	Key string `json:"key"`
	// Value is the value dkctl wrote.
	Value string `json:"value"`
	// Created is true when dkctl created the file.
	Created bool `json:"created,omitempty"`
}

// invalidPathCharsRX is copied verbatim from K9s v0.60.0
// internal/config/data/helpers.go (https://github.com/derailed/k9s),
// Copyright Authors of K9s, licensed under the Apache License 2.0.
// Modified for dkctl: copied into this package because the k9s package is
// internal.
var invalidPathCharsRX = regexp.MustCompile(`[:/]+`)

// SanitizeFileName mirrors k9s' data.SanitizeFileName so that dkctl writes
// per-context files where k9s looks for them: every run of ':' and/or '/'
// becomes a single '-'.
func SanitizeFileName(name string) string {
	return invalidPathCharsRX.ReplaceAllString(name, "-")
}

// ContextDir returns the per-context directory (relative, slash-separated)
// of a dkctl context: clusters/<S(kubeconfig cluster entry)>/<S(context)>,
// which is where k9s looks for it (data.SanitizeContextSubpath).
func ContextDir(cluster, context string) string {
	return path.Join(ClustersDir, SanitizeFileName(kubeconfig.ClusterName(cluster)), SanitizeFileName(context))
}

// Render renders the dedicated k9s directory from the standard repository
// k9s/ directory and the personal overrides (spec 6.2.3 step 2).
func Render(o RenderOptions) (*RenderResult, error) {
	if o.K9sDir == "" {
		return nil, errors.New("k9s 설정 디렉터리가 지정되지 않았습니다")
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	res := &RenderResult{}
	if err := fsutil.EnsureDir(o.K9sDir); err != nil {
		return nil, err
	}

	prev, warn := LoadManifest(o.K9sDir)
	if warn != "" {
		res.Warnings = append(res.Warnings, warn)
	}

	outputs, err := buildOutputs(o, res)
	if err != nil {
		return nil, err
	}

	// Validate every target and prepare the partial edits before touching
	// anything, so that a bad target fails the run with nothing written.
	for _, rel := range sortedKeys(outputs) {
		if err := safeTarget(o.K9sDir, rel); err != nil {
			return nil, err
		}
	}
	partials, err := planPartial(o, prev, res)
	if err != nil {
		return nil, err
	}

	next := &Manifest{
		FormatVersion: ManifestFormatVersion,
		Files:         map[string]ManagedFile{},
		Partial:       map[string]PartialEntry{},
	}
	for rel, data := range outputs {
		next.Files[rel] = ManagedFile{SHA256: sha(data)}
	}
	for _, p := range partials {
		next.Partial[p.rel] = p.entry
	}

	// Write-ahead: record every file this run may create before creating it.
	// If the run fails half-way, the next render (for example the rollback
	// re-apply of sync) still knows about the new files and removes them.
	if err := writeManifest(o.K9sDir, unionManifest(prev, next)); err != nil {
		return nil, err
	}

	for _, rel := range sortedKeys(outputs) {
		changed, err := fsutil.WriteFileAtomicIfChanged(filepath.Join(o.K9sDir, filepath.FromSlash(rel)), outputs[rel], home.FilePerm)
		if err != nil {
			return nil, err
		}
		if changed {
			res.Written = append(res.Written, rel)
		}
	}

	for _, p := range partials {
		if p.data == nil {
			continue
		}
		if err := fsutil.WriteFileAtomic(p.full, p.data, home.FilePerm); err != nil {
			return nil, err
		}
		res.Written = append(res.Written, p.rel)
	}

	live := liveEntries(next)
	if err := undoPartial(o, prev, next, live, res); err != nil {
		return nil, err
	}

	// Remove fully managed files that were not produced this time.
	for _, rel := range sortedKeys(prev.Files) {
		if _, ok := next.Files[rel]; ok {
			continue
		}
		if err := checkManagedPath(o.K9sDir, rel); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("관리 파일 목록의 항목을 삭제하지 않았습니다(%q): %v", rel, err))
			continue
		}
		if sameAsLive(o.K9sDir, rel, live) {
			continue // the same file as one written this run (case-insensitive file system)
		}
		err := os.Remove(filepath.Join(o.K9sDir, filepath.FromSlash(rel)))
		switch {
		case err == nil:
			res.Removed = append(res.Removed, rel)
		case errors.Is(err, os.ErrNotExist):
		default:
			return nil, err
		}
	}

	if err := writeManifest(o.K9sDir, next); err != nil {
		return nil, err
	}
	return res, nil
}

// writeManifest persists m as <k9sDir>/.dkctl-managed.json.
func writeManifest(k9sDir string, m *Manifest) error {
	out := *m
	if len(out.Partial) == 0 {
		out.Partial = nil
	}
	mb, err := json.MarshalIndent(&out, "", "  ")
	if err != nil {
		return err
	}
	_, err = fsutil.WriteFileAtomicIfChanged(filepath.Join(k9sDir, ManifestFile), append(mb, '\n'), home.FilePerm)
	return err
}

// unionManifest returns a manifest listing every entry of prev and next
// (next wins for entries in both).
func unionManifest(prev, next *Manifest) *Manifest {
	u := &Manifest{
		FormatVersion: ManifestFormatVersion,
		Files:         make(map[string]ManagedFile, len(prev.Files)+len(next.Files)),
		Partial:       make(map[string]PartialEntry, len(prev.Partial)+len(next.Partial)),
	}
	for k, v := range prev.Files {
		u.Files[k] = v
	}
	for k, v := range next.Files {
		u.Files[k] = v
	}
	for k, v := range prev.Partial {
		u.Partial[k] = v
	}
	for k, v := range next.Partial {
		u.Partial[k] = v
	}
	return u
}

// liveEntries lists every path (full or partial) managed after this run.
func liveEntries(next *Manifest) []string {
	live := make([]string, 0, len(next.Files)+len(next.Partial))
	live = append(live, sortedKeys(next.Files)...)
	live = append(live, sortedKeys(next.Partial)...)
	return live
}

// sameAsLive reports whether the stale manifest entry rel names the same
// file as one of the live entries. On case-insensitive file systems (macOS
// APFS, Windows NTFS) skins/Dark.yaml and skins/dark.yaml are one file:
// removing the stale spelling would delete the file just written.
func sameAsLive(k9sDir, rel string, live []string) bool {
	var st os.FileInfo
	for _, l := range live {
		if l == rel || !strings.EqualFold(l, rel) {
			continue
		}
		if st == nil {
			s, err := os.Lstat(filepath.Join(k9sDir, filepath.FromSlash(rel)))
			if err != nil {
				return false
			}
			st = s
		}
		ls, err := os.Lstat(filepath.Join(k9sDir, filepath.FromSlash(l)))
		if err != nil {
			continue
		}
		if os.SameFile(st, ls) {
			return true
		}
	}
	return false
}

// LoadManifest reads <k9sDir>/.dkctl-managed.json. A missing manifest is
// empty; a corrupt or unknown-version manifest is empty and a warning is
// returned.
func LoadManifest(k9sDir string) (*Manifest, string) {
	empty := &Manifest{FormatVersion: ManifestFormatVersion, Files: map[string]ManagedFile{}, Partial: map[string]PartialEntry{}}
	p := filepath.Join(k9sDir, ManifestFile)
	bb, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return empty, ""
	}
	if err != nil {
		return empty, fmt.Sprintf("관리 파일 목록을 읽을 수 없어 빈 목록으로 처리합니다(%s): %v", p, err)
	}
	var m Manifest
	if err := json.Unmarshal(bb, &m); err != nil || m.FormatVersion != ManifestFormatVersion {
		if err == nil {
			err = fmt.Errorf("알 수 없는 formatVersion %d", m.FormatVersion)
		}
		return empty, fmt.Sprintf("관리 파일 목록이 손상되어 빈 목록으로 처리합니다(%s): %v", p, err)
	}
	if m.Files == nil {
		m.Files = map[string]ManagedFile{}
	}
	if m.Partial == nil {
		m.Partial = map[string]PartialEntry{}
	}
	return &m, ""
}

// ManagedCount returns the number of files (fully or partially) managed by
// dkctl in k9sDir, or 0 when there is no readable manifest.
func ManagedCount(k9sDir string) int {
	m, warn := LoadManifest(k9sDir)
	if warn != "" {
		return 0
	}
	return len(m.Files) + len(m.Partial)
}

// globalKinds maps each global file to its k9s schema kind and the only
// top-level key k9s reads from it.
var globalKinds = map[string]struct{ kind, top string }{
	ConfigFile:  {"config", "k9s"},
	HotkeysFile: {"hotkeys", "hotKeys"},
	AliasesFile: {"aliases", "aliases"},
	ViewsFile:   {"views", "views"},
}

// validateConfig checks a rendered document against the k9s schema of kind.
// Tests may replace it.
var validateConfig = k9scmd.ValidateConfig

// overrideRejected is the warning for a personal override that makes a
// rendered file fail the k9s schema; the standard-only content is used.
func overrideRejected(file string, err error) string {
	return fmt.Sprintf("경고: 개인 오버라이드를 적용하지 않고 표준 설정만 씁니다(%s): k9s 스키마 검증 실패: %s", file, joinLines(err.Error()))
}

// joinLines turns a multi-line (errors.Join) message into one line.
func joinLines(s string) string {
	var parts []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			parts = append(parts, l)
		}
	}
	return strings.Join(parts, "; ")
}

// warnUnknownTopKeys warns about top-level keys of an override file that
// k9s does not read (for example hotkeys instead of hotKeys).
func warnUnknownTopKeys(res *RenderResult, file string, doc map[string]any, top string) {
	for _, k := range sortedKeys(doc) {
		if k != top {
			res.Warnings = append(res.Warnings, fmt.Sprintf("경고: 개인 오버라이드에 k9s가 읽지 않는 최상위 키가 있습니다: %q (%s). 올바른 최상위 키: %q", k, file, top))
		}
	}
}

// buildOutputs computes every fully managed file (relative slash path ->
// content). Personal overrides that make a file fail the k9s schema are
// dropped for that file with a warning in res.
func buildOutputs(o RenderOptions, res *RenderResult) (map[string][]byte, error) {
	out := map[string][]byte{}

	// Global files.
	for _, name := range globalFiles {
		std, stdOK, err := readYAMLFile(o.StandardK9sDir, name)
		if err != nil {
			return nil, err
		}
		ov, ovOK, err := readYAMLFile(o.OverridesDir, name)
		if err != nil {
			return nil, err
		}
		if !stdOK && !ovOK && name != ConfigFile {
			continue
		}
		render := func(over map[string]any) ([]byte, error) {
			merged := DeepMerge(std, over)
			if name == ConfigFile {
				if o.Standard != nil && o.Standard.K9s.DefaultSkin != "" && getString(merged, "k9s", "ui", "skin") == "" {
					setPath(merged, o.Standard.K9s.DefaultSkin, "k9s", "ui", "skin")
				}
				ApplyForcedKeys(merged)
			}
			return marshal(merged)
		}
		bb, err := render(ov)
		if err != nil {
			return nil, err
		}
		if ovOK {
			gk := globalKinds[name]
			ovFile := filepath.Join(o.OverridesDir, name)
			warnUnknownTopKeys(res, ovFile, ov, gk.top)
			if verr := validateConfig(gk.kind, bb); verr != nil {
				base, err := render(nil)
				if err != nil {
					return nil, err
				}
				// Blame the override only when the standard alone is valid
				// (the standard itself is validated by sync) or absent.
				if !stdOK || validateConfig(gk.kind, base) == nil {
					res.Warnings = append(res.Warnings, overrideRejected(ovFile, verr))
					if !stdOK && name != ConfigFile {
						continue
					}
					bb = base
				}
			}
		}
		out[name] = bb
	}

	// plugins.yaml.
	plugins, havePlugins, err := standardPlugins(o.StandardK9sDir)
	if err != nil {
		return nil, err
	}
	renderPlugins := func(pm map[string]any) ([]byte, error) {
		filtered, err := FilterPluginsByOS(pm, o.GOOS)
		if err != nil {
			return nil, err
		}
		return marshal(map[string]any{"plugins": filtered})
	}
	ovDoc, ovOK, err := readYAMLFile(o.OverridesDir, PluginsFile)
	if err != nil {
		return nil, err
	}
	if ovOK {
		ovFile := filepath.Join(o.OverridesDir, PluginsFile)
		ovPlugins, err := pluginsMap(ovDoc, ovFile)
		if err != nil {
			return nil, err
		}
		bb, err := renderPlugins(DeepMerge(plugins, ovPlugins))
		if err != nil {
			return nil, err
		}
		out[PluginsFile] = bb
		if verr := validateConfig("plugins", bb); verr != nil {
			base, err := renderPlugins(plugins)
			if err != nil {
				return nil, err
			}
			if !havePlugins || validateConfig("plugins", base) == nil {
				res.Warnings = append(res.Warnings, overrideRejected(ovFile, verr))
				delete(out, PluginsFile)
			}
		}
	}
	if _, done := out[PluginsFile]; havePlugins && !done {
		bb, err := renderPlugins(plugins)
		if err != nil {
			return nil, err
		}
		out[PluginsFile] = bb
	}

	// skins/: standard first, overrides win.
	for _, root := range []string{o.StandardK9sDir, o.OverridesDir} {
		files, err := listRegularFiles(root, SkinsDir)
		if err != nil {
			return nil, err
		}
		for _, name := range files {
			if !isYAML(name) {
				continue
			}
			bb, _, err := readRegular(root, path.Join(SkinsDir, name))
			if err != nil {
				return nil, err
			}
			full := filepath.Join(root, SkinsDir, name)
			if err := validYAML(bb); err != nil {
				return nil, fmt.Errorf("스킨 파일을 해석할 수 없습니다(%s): %w", full, err)
			}
			if root == o.OverridesDir {
				if verr := validateConfig("skin", bb); verr != nil {
					res.Warnings = append(res.Warnings, overrideRejected(full, verr))
					continue
				}
			}
			out[path.Join(SkinsDir, name)] = bb
		}
	}

	// Per-context directories.
	if o.Catalog != nil {
		for _, c := range o.Catalog.Clusters {
			contexts := []string{kubeconfig.ContextName(c.Name, catalog.RO)}
			if c.HasRW() {
				contexts = append(contexts, kubeconfig.ContextName(c.Name, catalog.RW))
			}
			for _, name := range contextFiles {
				rel := path.Join(ClustersDir, c.Name, name)
				doc, ok, err := readYAMLFile(o.StandardK9sDir, rel)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
				if name == PluginsFile {
					pm, err := pluginsMap(doc, filepath.Join(o.StandardK9sDir, filepath.FromSlash(rel)))
					if err != nil {
						return nil, err
					}
					filtered, err := FilterPluginsByOS(pm, o.GOOS)
					if err != nil {
						return nil, err
					}
					doc = map[string]any{"plugins": filtered}
				}
				bb, err := marshal(doc)
				if err != nil {
					return nil, err
				}
				for _, ctx := range contexts {
					out[path.Join(ContextDir(c.Name, ctx), name)] = bb
				}
			}
		}
	}
	return out, nil
}

// partialEdit is a planned edit of the skin key of an rw context config.yaml.
type partialEdit struct {
	rel   string
	full  string
	data  []byte // new content; nil when the file already has the skin
	entry PartialEntry
}

// planPartial prepares the skin key of rw contexts' config.yaml. It writes
// nothing.
func planPartial(o RenderOptions, prev *Manifest, res *RenderResult) ([]partialEdit, error) {
	rwSkin := ""
	if o.Standard != nil {
		rwSkin = o.Standard.K9s.RWSkin
	}
	if rwSkin == "" || o.Catalog == nil {
		return nil, nil
	}
	var out []partialEdit
	for _, c := range o.Catalog.Clusters {
		if !c.HasRW() {
			continue
		}
		rel := path.Join(ContextDir(c.Name, kubeconfig.ContextName(c.Name, catalog.RW)), ConfigFile)
		if err := safeTarget(o.K9sDir, rel); err != nil {
			return nil, err
		}
		full := filepath.Join(o.K9sDir, filepath.FromSlash(rel))
		doc, exists, err := readTargetYAML(full)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("rw 컨텍스트 k9s 설정을 갱신하지 않았습니다(%s): %v", rel, err))
			continue
		}
		created := !exists
		if p, ok := prev.Partial[rel]; ok && p.Created {
			created = true
		}
		e := partialEdit{rel: rel, full: full, entry: PartialEntry{Key: contextSkinKey, Value: rwSkin, Created: created}}
		if getString(doc, "k9s", "skin") != rwSkin {
			setPath(doc, rwSkin, "k9s", "skin")
			bb, err := marshal(doc)
			if err != nil {
				return nil, err
			}
			e.data = bb
		}
		out = append(out, e)
	}
	return out, nil
}

// undoPartial removes skin keys dkctl no longer manages.
func undoPartial(o RenderOptions, prev, next *Manifest, live []string, res *RenderResult) error {
	for _, rel := range sortedKeys(prev.Partial) {
		if _, ok := next.Partial[rel]; ok {
			continue
		}
		entry := prev.Partial[rel]
		if entry.Key != contextSkinKey {
			res.Warnings = append(res.Warnings, fmt.Sprintf("관리 파일 목록의 알 수 없는 키를 무시합니다(%q: %q)", rel, entry.Key))
			continue
		}
		if err := checkManagedPath(o.K9sDir, rel); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("관리 파일 목록의 항목을 수정하지 않았습니다(%q): %v", rel, err))
			continue
		}
		if sameAsLive(o.K9sDir, rel, live) {
			continue // the same file as one managed this run (case-insensitive file system)
		}
		full := filepath.Join(o.K9sDir, filepath.FromSlash(rel))
		doc, exists, err := readTargetYAML(full)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("k9s 컨텍스트 설정을 수정하지 않았습니다(%s): %v", rel, err))
			continue
		}
		if !exists || getString(doc, "k9s", "skin") != entry.Value {
			continue // gone, or changed by someone else: leave it alone
		}
		k9s, _ := doc["k9s"].(map[string]any)
		delete(k9s, "skin")
		if entry.Created && len(k9s) == 0 && len(doc) == 1 {
			if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			res.Removed = append(res.Removed, rel)
			continue
		}
		bb, err := marshal(doc)
		if err != nil {
			return err
		}
		if err := fsutil.WriteFileAtomic(full, bb, home.FilePerm); err != nil {
			return err
		}
		res.Written = append(res.Written, rel)
	}
	return nil
}

// standardPlugins merges <std>/plugins/*.yaml (lexicographic order) into one
// plugins map. Duplicate plugin names across files are an error.
func standardPlugins(stdDir string) (map[string]any, bool, error) {
	files, err := listRegularFiles(stdDir, PluginsDir)
	if err != nil {
		return nil, false, err
	}
	merged := map[string]any{}
	from := map[string]string{}
	found := false
	for _, name := range files {
		if !isYAML(name) {
			continue
		}
		rel := path.Join(PluginsDir, name)
		doc, _, err := readYAMLFile(stdDir, rel)
		if err != nil {
			return nil, false, err
		}
		pm, err := pluginsMap(doc, filepath.Join(stdDir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, false, err
		}
		found = true
		for _, k := range sortedKeys(pm) {
			if prevFile, dup := from[k]; dup {
				return nil, false, fmt.Errorf("플러그인 이름이 두 파일에 중복되어 있습니다: %q (%s, %s)", k, prevFile, rel)
			}
			from[k] = rel
			merged[k] = pm[k]
		}
	}
	return merged, found, nil
}

// pluginsMap returns doc["plugins"], requiring it to be the only top-level
// key and a map.
func pluginsMap(doc map[string]any, file string) (map[string]any, error) {
	for k := range doc {
		if k != "plugins" {
			return nil, fmt.Errorf("플러그인 파일의 최상위 키는 plugins여야 합니다(%s: %q)", file, k)
		}
	}
	raw, ok := doc["plugins"]
	if !ok || raw == nil {
		return map[string]any{}, nil
	}
	pm, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("plugins 값이 맵이 아닙니다(%s)", file)
	}
	return pm, nil
}

// FilterPluginsByOS drops plugins whose x-dkctl-os list does not contain
// goos and removes the x-dkctl-os key from the kept ones. Plugins without
// the key are kept. An unknown OS name is an error. plugins is not
// modified.
func FilterPluginsByOS(plugins map[string]any, goos string) (map[string]any, error) {
	out := make(map[string]any, len(plugins))
	for _, name := range sortedKeys(plugins) {
		p, ok := plugins[name].(map[string]any)
		if !ok {
			out[name] = plugins[name]
			continue
		}
		raw, has := p[OSKey]
		if !has {
			out[name] = p
			continue
		}
		oses, err := osList(raw)
		if err != nil {
			return nil, fmt.Errorf("플러그인 %q의 %s: %w", name, OSKey, err)
		}
		keep := false
		for _, s := range oses {
			if s == goos {
				keep = true
			}
		}
		if !keep {
			continue
		}
		cp := make(map[string]any, len(p))
		for k, v := range p {
			if k != OSKey {
				cp[k] = v
			}
		}
		out[name] = cp
	}
	return out, nil
}

func osList(raw any) ([]string, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, errors.New("목록이어야 합니다")
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		s, ok := v.(string)
		if !ok || !isKnownOS(s) {
			return nil, fmt.Errorf("알 수 없는 OS %v (linux|darwin|windows)", v)
		}
		out = append(out, s)
	}
	return out, nil
}

func isKnownOS(s string) bool {
	for _, k := range KnownOS {
		if s == k {
			return true
		}
	}
	return false
}

// DeepMerge returns base with over merged on top: maps are merged per key
// recursively (over wins), anything else (lists, scalars) is replaced.
// Neither input is modified.
func DeepMerge(base, over map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(over))
	for k, v := range base {
		out[k] = cloneValue(v)
	}
	for k, v := range over {
		bm, bok := out[k].(map[string]any)
		om, ook := v.(map[string]any)
		if bok && ook {
			out[k] = DeepMerge(bm, om)
			continue
		}
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return DeepMerge(t, nil)
	case []any:
		cp := make([]any, len(t))
		for i := range t {
			cp[i] = cloneValue(t[i])
		}
		return cp
	default:
		return v
	}
}

func getString(doc map[string]any, keys ...string) string {
	var cur any = doc
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = m[k]
	}
	s, _ := cur.(string)
	return s
}

func setPath(doc map[string]any, value any, keys ...string) {
	cur := doc
	for _, k := range keys[:len(keys)-1] {
		next, ok := cur[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[k] = next
		}
		cur = next
	}
	cur[keys[len(keys)-1]] = value
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func isYAML(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".yaml" || ext == ".yml"
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// cleanRel validates a slash-separated relative path: not absolute, no
// volume, no "." or ".." components, not empty.
func cleanRel(rel string) (string, error) {
	if rel == "" {
		return "", errors.New("빈 경로")
	}
	if strings.Contains(rel, `\`) {
		return "", errors.New("역슬래시가 포함된 경로")
	}
	if path.IsAbs(rel) || filepath.IsAbs(filepath.FromSlash(rel)) || filepath.VolumeName(filepath.FromSlash(rel)) != "" {
		return "", errors.New("절대 경로")
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("허용되지 않는 경로 요소(.., ., 빈 요소)")
		}
	}
	return rel, nil
}

// symlinkError reports a symlink found where dkctl requires a regular file
// or directory.
type symlinkError struct{ path string }

func (e *symlinkError) Error() string {
	return "심볼릭 링크는 허용되지 않습니다: " + e.path
}

// noSymlinkBelow checks that no component of root/rel (below root) is a
// symlink. Missing components are fine. It reports whether the leaf exists.
func noSymlinkBelow(root, rel string) (leaf os.FileInfo, err error) {
	cur := root
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return nil, &symlinkError{path: cur}
		}
		if i == len(parts)-1 {
			return st, nil
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("디렉터리가 아닙니다: %s", cur)
		}
	}
	return nil, nil
}

// checkManagedPath validates a manifest entry before dkctl modifies or
// deletes it: a clean relative path inside k9sDir with no symlink along it.
func checkManagedPath(k9sDir, rel string) error {
	if _, err := cleanRel(rel); err != nil {
		return err
	}
	st, err := noSymlinkBelow(k9sDir, rel)
	if err != nil {
		return err
	}
	if st != nil && !st.Mode().IsRegular() {
		return fmt.Errorf("일반 파일이 아닙니다: %s", rel)
	}
	return nil
}

// safeTarget validates a file dkctl is about to write inside k9sDir.
func safeTarget(k9sDir, rel string) error {
	if err := checkManagedPath(k9sDir, rel); err != nil {
		var se *symlinkError
		if errors.As(err, &se) {
			return fmt.Errorf("심볼릭 링크에는 쓸 수 없습니다: %q. 이 링크를 지우고 'dkctl config apply'를 실행하세요", se.path)
		}
		return fmt.Errorf("k9s 설정 파일을 쓸 수 없습니다(%s): %w", rel, err)
	}
	return nil
}

// readRegular reads root/rel, which must be a regular file reached without
// symlinks. A missing file (or root) is reported with ok=false.
func readRegular(root, rel string) ([]byte, bool, error) {
	if root == "" {
		return nil, false, nil
	}
	if _, err := cleanRel(rel); err != nil {
		return nil, false, fmt.Errorf("허용되지 않는 경로 %q: %w", rel, err)
	}
	st, err := noSymlinkBelow(root, rel)
	if err != nil {
		return nil, false, err
	}
	if st == nil {
		return nil, false, nil
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	if !st.Mode().IsRegular() {
		return nil, false, fmt.Errorf("일반 파일이 아닙니다: %s", full)
	}
	bb, err := os.ReadFile(full)
	if err != nil {
		return nil, false, err
	}
	return bb, true, nil
}

// readYAMLFile reads and parses root/rel as a YAML map.
func readYAMLFile(root, rel string) (map[string]any, bool, error) {
	bb, ok, err := readRegular(root, rel)
	if err != nil || !ok {
		return map[string]any{}, ok, err
	}
	doc, err := parseMap(bb)
	if err != nil {
		return nil, false, fmt.Errorf("YAML을 해석할 수 없습니다(%s): %w", filepath.Join(root, filepath.FromSlash(rel)), err)
	}
	return doc, true, nil
}

// readTargetYAML reads a file inside the k9s dir (written by k9s).
func readTargetYAML(full string) (map[string]any, bool, error) {
	bb, err := os.ReadFile(full)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	doc, err := parseMap(bb)
	if err != nil {
		return nil, true, err
	}
	return doc, true, nil
}

// listRegularFiles lists the regular files in root/dir (sorted). A missing
// directory yields nothing; symlinks or other non-regular entries are an
// error; subdirectories are an error as well.
func listRegularFiles(root, dir string) ([]string, error) {
	if root == "" {
		return nil, nil
	}
	st, err := noSymlinkBelow(root, dir)
	if err != nil {
		return nil, err
	}
	if st == nil {
		return nil, nil
	}
	full := filepath.Join(root, filepath.FromSlash(dir))
	if !st.IsDir() {
		return nil, fmt.Errorf("디렉터리가 아닙니다: %s", full)
	}
	ents, err := os.ReadDir(full)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if !e.Type().IsRegular() {
			return nil, fmt.Errorf("일반 파일이 아닌 항목은 허용되지 않습니다: %s", filepath.Join(full, e.Name()))
		}
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out, nil
}
