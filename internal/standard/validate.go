// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	k9scmd "github.com/derailed/k9s/cmd"
	"sigs.k8s.io/yaml"

	"github.com/ideyedi/dkctl/internal/catalog"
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
	return strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")
}

// readYAMLMap parses a YAML document strictly (duplicate keys are errors)
// into a generic map. An empty document yields a nil map.
func readYAMLMap(data []byte) (map[string]any, error) {
	js, err := yaml.YAMLToJSONStrict(data)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(js)) == "null" {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal(js, &m); err != nil {
		return nil, errors.New("최상위가 맵이 아닙니다")
	}
	return m, nil
}

// validateTree validates the repository checked out at dir. files is the
// manifest of dir (used to enumerate k9s files); version is the running
// dkctl version.
func validateTree(dir string, files map[string]string, version string) *validation {
	v := &validation{}

	// dkctl.yaml
	if data, err := os.ReadFile(filepath.Join(dir, StandardFile)); err != nil {
		v.problem("%s: 파일이 없습니다", StandardFile)
	} else if std, err := catalog.ParseStandard(data); err != nil {
		v.problem("%s: %v", StandardFile, err)
	} else {
		vc, err := std.Validate(version)
		if err != nil {
			v.problem("%s: %v", StandardFile, err)
		} else {
			v.Standard = std
			if vc.Skipped && vc.Warning != "" {
				v.warn("%s", vc.Warning)
			}
		}
	}

	// clusters.yaml
	if data, err := os.ReadFile(filepath.Join(dir, CatalogFile)); err != nil {
		v.problem("%s: 파일이 없습니다", CatalogFile)
	} else if cc, err := catalog.ParseCatalog(data); err != nil {
		v.problem("%s: %v", CatalogFile, err)
	} else if err := cc.Validate(); err != nil {
		var ve *catalog.ValidationError
		if errors.As(err, &ve) {
			for _, p := range ve.Problems {
				v.problem("%s: %s", CatalogFile, p)
			}
		} else {
			v.problem("%s: %v", CatalogFile, err)
		}
	} else {
		v.Catalog = cc
	}

	validateK9s(v, dir, files)
	return v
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
	for _, rel := range k9sFiles {
		display := path.Join(K9sDirName, rel)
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
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(display)))
		if err != nil {
			v.problem("%s: %v", display, err)
			continue
		}
		doc, err := readYAMLMap(data)
		if err != nil {
			v.problem("%s: YAML 파싱 실패: %v", display, err)
			continue
		}
		if doc == nil {
			continue
		}
		if topKey != "" {
			bad := false
			for k := range doc {
				if k != topKey {
					v.problem("%s: 최상위 키는 %q여야 합니다(알 수 없는 키 %q)", display, topKey, k)
					bad = true
				}
			}
			if bad {
				continue
			}
		}
		if kind == "plugins" {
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
					v.problem("%s: 플러그인 %q가 맵이 아닙니다", display, name)
					continue
				}
				if parts[0] == "plugins" {
					if prev, dup := pluginOwner[name]; dup {
						v.problem("%s: 플러그인 이름 %q가 %s와 중복됩니다", display, name, prev)
					} else {
						pluginOwner[name] = display
					}
				}
				_, present, err := pluginOSes(entry)
				if err != nil {
					v.problem("%s: 플러그인 %q: %v", display, name, err)
				}
				if cmd, _ := entry["command"].(string); !present && cmd != "kubectl" {
					v.warn("%s: 플러그인 %q는 command가 kubectl이 아닌데 %s가 없어 모든 OS에 배포됩니다", display, name, OSKey)
				}
				delete(entry, OSKey)
			}
		}
		bb, err := yaml.Marshal(doc)
		if err != nil {
			v.problem("%s: %v", display, err)
			continue
		}
		if err := k9scmd.ValidateConfig(kind, bb); err != nil {
			v.problem("%s: k9s 스키마 검증 실패: %s", display, oneLine(err.Error()))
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

// pluginOSes returns the x-dkctl-os list of a plugin entry. present is
// false when the key is absent.
func pluginOSes(entry map[string]any) (oses []string, present bool, err error) {
	raw, ok := entry[OSKey]
	if !ok {
		return nil, false, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, true, fmt.Errorf("%s는 OS 이름 목록이어야 합니다", OSKey)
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

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
