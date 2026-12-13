// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package k9scfg renders the dedicated k9s configuration directory
// (K9S_CONFIG_DIR = ~/.dkctl/k9s).
package k9scfg

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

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
		parsed, perr := parseMap(bb)
		if perr != nil {
			return fmt.Errorf("k9s 설정 파일을 읽을 수 없습니다(%s): %w. 'dkctl config apply'로 다시 만들거나 파일을 지우세요", path, perr)
		}
		doc = parsed
	case errors.Is(err, os.ErrNotExist):
	default:
		return err
	}
	if !ApplyForcedKeys(doc) && err == nil {
		return nil
	}
	out, err := marshal(doc)
	if err != nil {
		return err
	}
	if err := fsutil.EnsureDir(dir); err != nil {
		return dirWriteError(dir, err)
	}
	if err := fsutil.WriteFileAtomic(path, out, home.FilePerm); err != nil {
		return dirWriteError(dir, err)
	}
	return nil
}

// dirWriteError names the k9s directory instead of the (temporary) file
// name in a write error, keeping only the underlying OS error.
func dirWriteError(dir string, err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("k9s 설정 디렉터리 %s에 쓸 수 없습니다: %w", dir, err)
}
