// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	k9scmd "github.com/derailed/k9s/cmd"

	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/k9scfg"
)

// OSKey is the dkctl-only plugin key restricting a plugin to some OSes
// (6.2.1). Render removes it before k9s sees the file.
const OSKey = "x-dkctl-os"

// KnownOSes are the values allowed in x-dkctl-os.
var KnownOSes = []string{"linux", "darwin", "windows"}

// validation is the outcome of validating a standard repository tree
// (6.2.2 step 7).
type validation struct {
	Problems []string
	Warnings []string
	Standard *catalog.Standard
	Catalog  *catalog.ClusterCatalog
}

func (v *validation) problem(format string, args ...any) {
	v.Problems = append(v.Problems, fmt.Sprintf(format, args...))
}

func (v *validation) warn(format string, args ...any) {
	v.Warnings = append(v.Warnings, fmt.Sprintf(format, args...))
}

// k9sKind maps a path relative to k9s/ to the k9s validator kind and the
// required top-level key ("" = any). ok is false for unknown files.
func k9sKind(rel string) (kind, topKey string, ok bool) {
	parts := strings.Split(rel, "/")
	switch {
	case len(parts) == 1:
		switch parts[0] {
		case "config.yaml":
			return "config", "k9s", true
		case "hotkeys.yaml":
			return "hotkeys", "hotKeys", true
		case "aliases.yaml":
			return "aliases", "aliases", true
		case "views.yaml":
			return "views", "views", true
		}
	case len(parts) == 2 && parts[0] == "skins" && isYAML(parts[1]):
		return "skin", "", true
	case len(parts) == 2 && parts[0] == "plugins" && isYAML(parts[1]):
		return "plugins", "plugins", true
	case len(parts) == 3 && parts[0] == "clusters":
		switch parts[2] {
		case "hotkeys.yaml":
			return "hotkeys", "hotKeys", true
		case "aliases.yaml":
			return "aliases", "aliases", true
		case "plugins.yaml":
			return "plugins", "plugins", true
		}
	}
	return "", "", false
}

func isYAML(name string) bool {
	// Case-insensitive, as k9scfg.Render decides which files to copy.
	ext := strings.ToLower(path.Ext(name))
	return ext == ".yaml" || ext == ".yml"
}

// maxYAMLSize bounds every YAML file sync parses: the validation and the
// security diff run while standard/.lock is held, and their cost grows
// faster than the file.
const maxYAMLSize = 1 << 20

// readSmall reads a YAML file of the standard repository, refusing files
// larger than maxYAMLSize.
func readSmall(full, display string) ([]byte, error) {
	if st, err := os.Stat(full); err == nil && st.Size() > maxYAMLSize {
		return nil, fmt.Errorf("%s: 파일이 너무 큽니다(%d바이트, 최대 1MiB)", display, st.Size())
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", display, err)
	}
	return data, nil
}

// readYAMLMap parses a k9s YAML document with the parser k9s uses (yaml.v3,
// duplicate keys are errors). An empty document yields a nil map.
func readYAMLMap(data []byte) (map[string]any, error) {
	m, err := k9scfg.ParseYAMLMap(data)
	if err != nil || len(m) == 0 {
		return nil, err
	}
	return m, nil
}

// fileProblem records err of file once prefixed with the file name:
// catalog errors (*catalog.ValidationError) already carry it.
func (v *validation) fileProblem(file string, err error) {
	var ve *catalog.ValidationError
	if errors.As(err, &ve) && len(ve.Problems) > 0 {
		for _, p := range ve.Problems {
			v.problem("%s: %s", file, p)
		}
		return
	}
	if msg := err.Error(); strings.HasPrefix(msg, file+": ") {
		v.problem("%s", msg)
		return
	}
	v.problem("%s: %v", file, err)
}

// validateTree validates the repository checked out at dir. files is the
// manifest of dir (used to enumerate k9s files); version is the running
// dkctl version.
func validateTree(dir string, files map[string]string, version string) *validation {
	v := &validation{}

	// dkctl.yaml
	if _, ok := files[StandardFile]; !ok {
		v.problem("%s: 파일이 없습니다", StandardFile)
	} else if data, err := readSmall(filepath.Join(dir, StandardFile), StandardFile); err != nil {
		v.problem("%v", err)
	} else if std, err := catalog.ParseStandard(data); err != nil {
		v.fileProblem(StandardFile, err)
	} else {
		vc, err := std.Validate(version)
		if err != nil {
			v.fileProblem(StandardFile, err)
		} else {
			v.Standard = std
			if vc.Skipped && vc.Warning != "" {
				v.warn("%s", vc.Warning)
			}
		}
	}

	// clusters.yaml
	if _, ok := files[CatalogFile]; !ok {
		v.problem("%s: 파일이 없습니다", CatalogFile)
	} else if data, err := readSmall(filepath.Join(dir, CatalogFile), CatalogFile); err != nil {
		v.problem("%v", err)
	} else if cc, err := catalog.ParseCatalog(data); err != nil {
		v.fileProblem(CatalogFile, err)
	} else if err := cc.Validate(); err != nil {
		v.fileProblem(CatalogFile, err)
	} else {
		v.Catalog = cc
	}

	validateCase(v, files)
	validateK9s(v, dir, files)
	return v
}

// validateCase refuses the paths caseProblem reports, once per offending
// directory.
func validateCase(v *validation, files map[string]string) {
	var clusters []string
	if v.Catalog != nil {
		clusters = v.Catalog.Names()
	}
	rels := make([]string, 0, len(files))
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	seen := map[string]bool{}
	for _, rel := range rels {
		if p := caseProblem(rel, clusters); p != "" && !seen[p] {
			seen[p] = true
			v.problem("%s", p)
		}
	}
}

// k9sTopFiles are the files directly under k9s/ that apply reads.
var k9sTopFiles = map[string]bool{"config.yaml": true, "hotkeys.yaml": true, "aliases.yaml": true, "views.yaml": true}

// k9sTopNames are the names directly under k9s/ that apply reads, and
// k9sClusterFiles the files it reads in k9s/clusters/<name>/.
var (
	k9sTopNames     = []string{"config.yaml", "hotkeys.yaml", "aliases.yaml", "views.yaml", "plugins", "skins", "clusters"}
	k9sClusterFiles = []string{"hotkeys.yaml", "aliases.yaml", "plugins.yaml"}
)

// canonicalCase returns the name of canon that name matches when case is
// ignored but does not equal ("" when none).
func canonicalCase(name string, canon []string) string {
	for _, c := range canon {
		if name != c && strings.EqualFold(name, c) {
			return c
		}
	}
	return ""
}

// Names of the aws/config.example file `dkctl auth profiles --example`
// prints.
const (
	awsDirName     = "aws"
	awsExampleFile = "config.example"
)

// Why a case variant is refused, depending on who reads the canonical name.
const (
	// dkctl.yaml and clusters.yaml are looked up in the manifest by their
	// exact name: a variant is never applied, on any OS.
	caseNeverRead = "dkctl은 정확한 이름의 파일만 읽으므로 어떤 OS에서도 적용되지 않습니다"
	// k9s/ is rendered through the OS: a variant is read on a
	// case-insensitive file system only.
	caseK9sOS = "macOS·Windows에서만 적용되므로 허용하지 않습니다"
	// aws/config.example is printed through the OS as well.
	caseAWSOS = "macOS·Windows에서만 dkctl auth profiles --example 출력에 쓰이므로 허용하지 않습니다"
)

// caseProblem reports a path of the repository (relative, "/"-separated)
// whose components differ only in case from a name dkctl reads. sync looks
// up dkctl.yaml and clusters.yaml by their exact name, so Dkctl.yaml is
// never read. k9scfg.Render opens the k9s names through the OS, and
// `dkctl auth profiles --example` aws/config.example, so on a
// case-insensitive file system (macOS, Windows) k9s/Plugins/x.yaml or
// k9s/Config.yaml would be applied without being validated, while Linux
// ignores them. They are refused on every OS. clusters are the catalog
// cluster names (lower case).
func caseProblem(rel string, clusters []string) string {
	parts := strings.Split(rel, "/")
	bad := func(i int, canon, why string) string {
		got := strings.Join(parts[:i+1], "/")
		want := strings.Join(append(slices.Clone(parts[:i]), canon), "/")
		return fmt.Sprintf("%s: 이름의 대소문자가 표준 레이아웃과 다릅니다. 정확한 이름: %s (%s)", got, want, why)
	}
	if c := canonicalCase(parts[0], []string{StandardFile, CatalogFile}); c != "" && len(parts) == 1 {
		return bad(0, c, caseNeverRead)
	}
	if c := canonicalCase(parts[0], []string{K9sDirName}); c != "" {
		return bad(0, c, caseK9sOS)
	}
	if want := awsDirName + "/" + awsExampleFile; len(parts) == 2 && rel != want && strings.EqualFold(rel, want) {
		return fmt.Sprintf("%s: 이름의 대소문자가 표준 레이아웃과 다릅니다. 정확한 이름: %s (%s)", rel, want, caseAWSOS)
	}
	if parts[0] != K9sDirName || len(parts) < 2 {
		return ""
	}
	if c := canonicalCase(parts[1], k9sTopNames); c != "" {
		return bad(1, c, caseK9sOS)
	}
	if parts[1] != "clusters" || len(parts) < 3 {
		return ""
	}
	if c := canonicalCase(parts[2], clusters); c != "" {
		return bad(2, c, caseK9sOS)
	}
	if len(parts) == 4 {
		if c := canonicalCase(parts[3], k9sClusterFiles); c != "" {
			return bad(3, c, caseK9sOS)
		}
	}
	return ""
}

// k9sPathProblem applies the path rules of k9scfg.Render to rel (relative
// to k9s/) so that a tree sync accepts is one apply can render: Render
// rejects a subdirectory of skins/ or plugins/, a file where it expects a
// directory (or the reverse) and a path it cannot use as is (a backslash
// is a separator on Windows). Deeper directories under clusters/<name>/
// are rejected as well: apply would ignore them silently.
func k9sPathProblem(rel string) string {
	if strings.Contains(rel, `\`) {
		return "역슬래시가 포함된 경로는 허용되지 않습니다"
	}
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return "허용되지 않는 경로 요소(.., ., 빈 요소)가 있습니다"
		}
	}
	switch parts[0] {
	case "skins", "plugins":
		switch {
		case len(parts) == 1:
			return fmt.Sprintf("디렉터리여야 하는 경로입니다: k9s/%s", parts[0])
		case len(parts) > 2:
			return fmt.Sprintf("k9s/%s 아래에는 하위 디렉터리를 둘 수 없습니다(k9s/%s)", parts[0], strings.Join(parts[:2], "/"))
		}
	case "clusters":
		switch {
		case len(parts) <= 2:
			return "k9s/clusters 아래에는 클러스터 이름의 디렉터리만 둘 수 있습니다"
		case len(parts) > 3:
			return fmt.Sprintf("k9s/clusters/<클러스터> 아래에는 하위 디렉터리를 둘 수 없습니다(k9s/%s)", strings.Join(parts[:3], "/"))
		}
	default:
		if len(parts) > 1 && k9sTopFiles[parts[0]] {
			return fmt.Sprintf("파일이어야 하는 경로입니다: k9s/%s", parts[0])
		}
	}
	return ""
}

func validateK9s(v *validation, dir string, files map[string]string) {
	var k9sFiles []string
	for rel := range files {
		if strings.HasPrefix(rel, K9sDirName+"/") {
			k9sFiles = append(k9sFiles, strings.TrimPrefix(rel, K9sDirName+"/"))
		}
	}
	sort.Strings(k9sFiles)

	pluginOwner := map[string]string{} // plugin name → file (k9s/plugins/*)
	reportedDirs := map[string]bool{}
	var clusters []string
	if v.Catalog != nil {
		clusters = v.Catalog.Names()
	}
	for _, rel := range k9sFiles {
		display := path.Join(K9sDirName, rel)
		if caseProblem(display, clusters) != "" {
			continue // reported by validateCase
		}
		if p := k9sPathProblem(rel); p != "" {
			// One line per offending directory, not per file in it.
			if !reportedDirs[p] {
				reportedDirs[p] = true
				v.problem("%s: %s", display, p)
			}
			continue
		}
		kind, topKey, ok := k9sKind(rel)
		if !ok {
			if isYAML(rel) {
				v.warn("%s: 알 수 없는 k9s 파일이라 적용되지 않습니다", display)
			}
			continue
		}
		if kind == "" {
			continue
		}
		parts := strings.Split(rel, "/")
		if parts[0] == "clusters" && v.Catalog != nil && v.Catalog.Find(parts[1]) == nil {
			v.warn("%s: 카탈로그에 없는 클러스터 %q의 설정입니다", display, parts[1])
		}
		data, err := readSmall(filepath.Join(dir, filepath.FromSlash(display)), display)
		if err != nil {
			v.problem("%v", err)
			continue
		}
		doc, err := readYAMLMap(data)
		if err != nil {
			v.problem("%s: YAML 파싱 실패: %s", display, catalog.YAMLErrorText(err))
			continue
		}
		if doc == nil {
			continue
		}
		if topKey != "" {
			bad := false
			for k := range doc {
				if k != topKey {
					v.problem("%s: 알 수 없는 최상위 키 %q (최상위 키는 %s 하나만 둡니다)", display, k, topKey)
					bad = true
				}
			}
			if bad {
				continue
			}
		}
		var missing []string
		switch kind {
		case "plugins":
			plugins, ok := doc["plugins"].(map[string]any)
			if !ok && doc["plugins"] != nil {
				v.problem("%s: plugins는 맵이어야 합니다", display)
				continue
			}
			names := make([]string, 0, len(plugins))
			for n := range plugins {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, name := range names {
				entry, ok := plugins[name].(map[string]any)
				if !ok {
					v.problem("%s: 플러그인 %q: 맵이어야 합니다", display, name)
					continue
				}
				if parts[0] == "plugins" {
					if prev, dup := pluginOwner[name]; dup {
						v.problem("%s: 중복된 플러그인 이름 %q (먼저 정의한 파일: %s)", display, name, prev)
					} else {
						pluginOwner[name] = display
					}
				}
				_, present, err := pluginOSes(entry)
				if err != nil {
					v.problem("%s: 플러그인 %q: %v", display, name, err)
				}
				// A missing command is a schema error reported below; the
				// OS warning would talk about a command that does not exist.
				if cmd, _ := entry["command"].(string); !present && cmd != "" && cmd != "kubectl" {
					v.warn("%s: 플러그인 %q: command가 kubectl이 아닌데 "+OSKey+" 항목이 없어 모든 OS에 배포됩니다", display, name)
				}
				delete(entry, OSKey)
				for _, f := range pluginRequired {
					if _, ok := entry[f]; !ok {
						missing = append(missing, fmt.Sprintf("plugins.%s.%s: 필수 항목이 없습니다", name, f))
					}
				}
				warnShortCut(v, display, "플러그인", name, entry)
			}
		case "hotkeys":
			hk, _ := doc["hotKeys"].(map[string]any)
			names := make([]string, 0, len(hk))
			for n := range hk {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, name := range names {
				if entry, ok := hk[name].(map[string]any); ok {
					warnShortCut(v, display, "핫키", name, entry)
				}
			}
		}
		if len(missing) > 0 {
			// The k9s schema would report the same, without the plugin
			// names and once per alternative plugin file layout.
			v.problem("%s: k9s 스키마 검증 실패: %s", display, strings.Join(missing, "; "))
			continue
		}
		bb, err := k9scfg.MarshalYAML(doc)
		if err != nil {
			v.problem("%s: %v", display, err)
			continue
		}
		if err := k9scmd.ValidateConfig(kind, bb); err != nil {
			v.problem("%s: k9s 스키마 검증 실패: %s", display, strings.Join(schemaMessages(kind, doc, err), "; "))
		}
	}

	if v.Standard != nil {
		for _, skin := range v.Standard.SkinNames() {
			if _, ok := files[path.Join(K9sDirName, "skins", skin+".yaml")]; !ok {
				v.problem("%s: 스킨 %q에 해당하는 k9s/skins/%s.yaml이 없습니다", StandardFile, skin, skin)
			}
		}
	}
}

// pluginRequired are the fields the k9s plugin schema requires.
var pluginRequired = []string{"shortCut", "description", "scopes", "command"}

// schemaNoise are messages of the alternative plugin file layouts k9s also
// tries (a single plugin, a map of plugins without the plugins: key). The
// files sync accepts always use the plugins: layout.
func schemaNoise(msg string) bool {
	if msg == "Additional property plugins is not allowed" {
		return true
	}
	for _, f := range pluginRequired {
		if msg == f+" is required" {
			return true
		}
	}
	return false
}

// schemaMessages turns a k9s schema error into one message per problem.
// For plugin files, each plugin is validated alone to name it, and the
// messages of the alternative layouts are dropped.
func schemaMessages(kind string, doc map[string]any, err error) []string {
	if kind == "plugins" {
		if plugins, ok := doc["plugins"].(map[string]any); ok {
			names := make([]string, 0, len(plugins))
			for n := range plugins {
				names = append(names, n)
			}
			sort.Strings(names)
			var out []string
			for _, name := range names {
				bb, merr := k9scfg.MarshalYAML(map[string]any{"plugins": map[string]any{name: plugins[name]}})
				if merr != nil {
					continue
				}
				perr := k9scmd.ValidateConfig(kind, bb)
				if perr == nil {
					continue
				}
				for _, m := range splitSchemaError(perr) {
					if !schemaNoise(m) {
						out = append(out, fmt.Sprintf("plugins.%s: %s", name, m))
					}
				}
			}
			if len(out) > 0 {
				return dedupe(out)
			}
		}
	}
	return dedupe(splitSchemaError(err))
}

// splitSchemaError splits the joined gojsonschema descriptions of a k9s
// validation error.
func splitSchemaError(err error) []string {
	var out []string
	for _, l := range strings.Split(err.Error(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Shortcuts k9s binds itself (dkctl-k9s internal/ui/app.go and
// internal/view/app.go for every view, table.go and browser.go for every
// resource table).
//
// Plugins and hotkeys are both loaded into the table's actions: one on a
// table key fails to load ("conflicts with built-in shortcut", "duplicate
// hotkey") unless it sets override: true. The app keys are handled before
// the table sees the key and their actions always consume it outside the
// command prompt (Ctrl-P saves the k9s config), so a plugin or hotkey on
// one of them never runs, override or not. App keys whose action passes
// the key on (Ctrl-R, Ctrl-U, Ctrl-Q and Enter outside the prompt) are not
// listed here.
var (
	k9sAppKeys   = []string{"Ctrl-A", "Ctrl-C", "Ctrl-E", "Ctrl-G", "Ctrl-P", "?"}
	k9sTableKeys = []string{
		"Shift-A", "Shift-N", "Shift-O", "Shift-S", "Ctrl-D", "Ctrl-R", "Ctrl-S", "Ctrl-W", "Ctrl-Z", "Ctrl-Space", `Ctrl-\`,
		"Esc", "Enter", "/", "space", "c", "d", "e", "q", "y",
	}
)

// unknownSingleKey reports a one-character shortCut k9s cannot parse:
// its key names (tcell.KeyNames plus dkctl-k9s internal/ui/key.go) have
// no other one-character names than a-z, 0-9, "?" and "/". k9s rejects
// such an entry ("invalid key specified") and does not load it, so
// "[", "]", "-" and ":" (bound by k9s itself) cannot be used either.
func unknownSingleKey(key string) bool {
	if len(key) != 1 {
		return false
	}
	c := key[0]
	return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '?' && c != '/'
}

// warnShortCut warns when the shortCut of the plugin or hotkey entry is a
// k9s built-in key or a one-character name k9s does not know. label is
// "플러그인" or "핫키".
func warnShortCut(v *validation, display, label, name string, entry map[string]any) {
	key, _ := entry["shortCut"].(string)
	if key == "" {
		return
	}
	if unknownSingleKey(key) {
		v.warn("%s: %s %q의 shortCut %q: k9s가 인식하지 못하는 키 이름이라 이 항목을 불러오지 않습니다. 한 글자 키는 a-z, 0-9, ?, /만 쓸 수 있습니다(대문자는 Shift-A 형식)", display, label, name, key)
		return
	}
	if slices.Contains(k9sAppKeys, key) {
		v.warn("%s: %s %q의 shortCut %q: k9s 전역 단축키와 겹칩니다. k9s가 이 키를 먼저 처리하므로 override: true를 지정해도 실행되지 않습니다. 다른 키를 고르세요", display, label, name, key)
		return
	}
	if o, _ := entry["override"].(bool); o || !slices.Contains(k9sTableKeys, key) {
		return
	}
	v.warn("%s: %s %q의 shortCut %q: k9s 목록 화면의 기본 단축키와 겹칩니다. override: true를 지정하지 않으면 k9s가 불러오지 않습니다", display, label, name, key)
}

// pluginOSes returns the x-dkctl-os list of a plugin entry. present is
// false when the key is absent.
func pluginOSes(entry map[string]any) (oses []string, present bool, err error) {
	raw, ok := entry[OSKey]
	if !ok {
		return nil, false, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, true, errors.New(OSKey + " 값은 OS 이름 목록이어야 합니다")
	}
	for _, it := range list {
		s, ok := it.(string)
		if !ok || !knownOS(s) {
			return nil, true, fmt.Errorf("%s: 알 수 없는 OS %v (허용: %s)", OSKey, it, strings.Join(KnownOSes, ", "))
		}
		oses = append(oses, s)
	}
	return oses, true, nil
}

func knownOS(s string) bool {
	for _, k := range KnownOSes {
		if s == k {
			return true
		}
	}
	return false
}
