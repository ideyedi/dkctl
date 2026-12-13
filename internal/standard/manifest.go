// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// UnsafePathError lists entries that failed the path-safety check
// (6.2.2 step 7): anything that is not a regular file or directory, or a
// path that escapes the root.
type UnsafePathError struct {
	Problems []string
}

func (e *UnsafePathError) Error() string {
	return "안전하지 않은 경로: " + strings.Join(e.Problems, "; ")
}

// buildManifest walks root and returns slash-separated relative path →
// sha256 hex for every regular file. It fails with *UnsafePathError when
// an entry is a symlink, device, socket, pipe or otherwise irregular, or
// resolves outside root. With skipGit the top-level .git directory is
// ignored (staging before removal).
func buildManifest(root string) (map[string]string, error) {
	return walkManifest(root, false)
}

func walkManifest(root string, skipGit bool) (map[string]string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var problems []string
	err = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == absRoot {
			return nil
		}
		rel, rerr := filepath.Rel(absRoot, path)
		if rerr != nil || !localRel(rel) {
			problems = append(problems, fmt.Sprintf("%s: 루트 밖 경로", path))
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if skipGit && slashRel == ".git" {
			return filepath.SkipDir
		}
		info, lerr := os.Lstat(path)
		if lerr != nil {
			return lerr
		}
		mode := info.Mode()
		switch {
		case mode.IsDir():
			return nil
		case mode.IsRegular():
			sum, herr := fileSHA256(path)
			if herr != nil {
				return herr
			}
			out[slashRel] = sum
			return nil
		case mode&fs.ModeSymlink != 0:
			problems = append(problems, fmt.Sprintf("%s: 심볼릭 링크는 허용되지 않습니다", slashRel))
		default:
			problems = append(problems, fmt.Sprintf("%s: 일반 파일이 아닙니다(%s)", slashRel, mode.Type()))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return nil, &UnsafePathError{Problems: problems}
	}
	return out, nil
}

// localRel reports whether rel is a relative path that stays inside its
// base after cleaning.
func localRel(rel string) bool {
	if rel == "" || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return false
	}
	c := filepath.Clean(rel)
	return c != ".." && !strings.HasPrefix(c, ".."+string(filepath.Separator)) && filepath.IsLocal(c)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// manifestDiff is the per-path difference between two manifests.
type manifestDiff struct {
	Added, Removed, Changed []string
}

func (d manifestDiff) empty() bool {
	return len(d.Added)+len(d.Removed)+len(d.Changed) == 0
}

func (d manifestDiff) all() []string {
	out := append(append(append([]string{}, d.Added...), d.Removed...), d.Changed...)
	sort.Strings(out)
	return out
}

// without returns d without path.
func (d manifestDiff) without(path string) manifestDiff {
	drop := func(in []string) []string {
		var out []string
		for _, p := range in {
			if p != path {
				out = append(out, p)
			}
		}
		return out
	}
	return manifestDiff{Added: drop(d.Added), Removed: drop(d.Removed), Changed: drop(d.Changed)}
}

// diffManifests compares want (old) with got (new).
func diffManifests(want, got map[string]string) []string {
	return compareManifests(want, got).all()
}

func compareManifests(old, cur map[string]string) manifestDiff {
	var d manifestDiff
	for k, v := range cur {
		ov, ok := old[k]
		switch {
		case !ok:
			d.Added = append(d.Added, k)
		case ov != v:
			d.Changed = append(d.Changed, k)
		}
	}
	for k := range old {
		if _, ok := cur[k]; !ok {
			d.Removed = append(d.Removed, k)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Removed)
	sort.Strings(d.Changed)
	return d
}
