// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package k9scfg renders the dedicated k9s configuration directory
// (K9S_CONFIG_DIR = ~/.dkctl/k9s).
package k9scfg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"sigs.k8s.io/yaml"

	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
)

// ConfigFile is the k9s main configuration file name.
const ConfigFile = "config.yaml"

// ApplyForcedKeys sets the keys dkctl always enforces in the k9s main
// configuration, overriding the standard and personal overrides:
//
//	k9s.skipLatestRevCheck: true   (no call to api.github.com)
//	k9s.imageScans.enable:  false  (no vulnerability DB download)
//
// It reports whether doc changed.
func ApplyForcedKeys(doc map[string]any) bool {
	changed := false
	k9s, _ := doc["k9s"].(map[string]any)
	if k9s == nil {
		k9s = map[string]any{}
		doc["k9s"] = k9s
		changed = true
	}
	if v, ok := k9s["skipLatestRevCheck"].(bool); !ok || !v {
		k9s["skipLatestRevCheck"] = true
		changed = true
	}
	scans, _ := k9s["imageScans"].(map[string]any)
	if scans == nil {
		scans = map[string]any{}
		k9s["imageScans"] = scans
		changed = true
	}
	if v, ok := scans["enable"].(bool); !ok || v {
		scans["enable"] = false
		changed = true
	}
	return changed
}

// EnsureForcedConfig makes sure <dir>/config.yaml exists and carries the
// forced keys. A missing file is created with only those keys; an existing
// file is rewritten only when a forced key is missing or different.
func EnsureForcedConfig(dir string) error {
	path := filepath.Join(dir, ConfigFile)
	doc := map[string]any{}
	bb, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(bb) > 0 {
			if err := yaml.Unmarshal(bb, &doc); err != nil {
				return fmt.Errorf("k9s 설정 파일을 읽을 수 없습니다(%s): %w", path, err)
			}
			if doc == nil {
				doc = map[string]any{}
			}
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return err
	}
	if !ApplyForcedKeys(doc) && err == nil {
		return nil
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	if err := fsutil.EnsureDir(dir); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, out, home.FilePerm)
}
