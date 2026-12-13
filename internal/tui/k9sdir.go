// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/k9scfg"
)

// expandHome expands a leading "~" (alone, or followed by "/" or, on
// Windows, "\") to the user home. The shell does not expand "~" after
// "--flag=", so dkctl does it to avoid creating a directory named "~".
func expandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") && (runtime.GOOS != "windows" || !strings.HasPrefix(p, `~\`)) {
		return p, nil
	}
	uh := home.UserHome()
	if uh == "" {
		return "", errors.New("사용자 홈 디렉터리를 찾을 수 없어 '~'를 풀 수 없습니다. 절대 경로를 지정하세요")
	}
	return filepath.Join(uh, p[1:]), nil
}

// ResolveK9sDir checks a k9s config directory given with flag
// (--dkctl-k9s-dir, or --k9s-dir of 'dkctl config apply') and returns it
// as an absolute path. It applies the same rules as 'dkctl tui': see
// resolveK9sDir. The user's own K9S_CONFIG_DIR is read from the
// environment.
func ResolveK9sDir(p home.Paths, flag, v string) (string, error) {
	return resolveK9sDir(p, flag, v, userK9sConfigDir(p))
}

// UnmanagedK9sDirWarning returns the warning for a non-empty directory that
// dkctl has not managed before, or "" when there is nothing to warn about.
func UnmanagedK9sDirWarning(dir string) string {
	if !unmanagedK9sDir(dir) {
		return ""
	}
	return fmt.Sprintf("경고: dkctl이 관리하던 k9s 설정 디렉터리가 아닙니다: %s. dkctl이 이 디렉터리의 config.yaml을 다시 쓰고(주석은 사라집니다) 표준 k9s 설정을 씁니다.", dir)
}

// resolveK9sDir turns a k9s config dir value (given with flag) into an
// absolute path and refuses directories dkctl must not write to: dkctl
// rewrites config.yaml and renders the standard into the directory, and the
// user's own k9s configuration must never be written (spec D10, 5.5.2).
// Refused are:
//   - the k9s default directories and anything inside them;
//   - the user's own K9S_CONFIG_DIR (userK9sDir, read before dkctl
//     overwrites it; empty if unset) and anything inside it;
//   - broad directories such as the user home, the dkctl home or ~/.config,
//     and their parents;
//   - inside the dkctl home: everything except the default k9s dir itself
//     and a new, empty or dkctl-managed directory that is not one of the
//     entries dkctl keeps there (overrides, standard, cache, logs, bin,
//     kubeconfig, config.yaml, and anything inside the default k9s dir).
func resolveK9sDir(p home.Paths, flag, v, userK9sDir string) (string, error) {
	v, err := expandHome(v)
	if err != nil {
		return "", err
	}
	dir, err := filepath.Abs(v)
	if err != nil {
		return "", err
	}
	again := "dkctl은 지정한 디렉터리의 k9s 설정을 다시 쓰므로 새 디렉터리를 지정하세요"
	for _, d := range k9sDefaultDirs() {
		if within(d, dir) {
			return "", fmt.Errorf("%s 값으로 k9s 기본 설정 디렉터리는 쓸 수 없습니다: %s. %s", flag, d, again)
		}
	}
	if userK9sDir != "" {
		if u, err := filepath.Abs(userK9sDir); err == nil && within(u, dir) {
			return "", fmt.Errorf("%s 값으로 K9S_CONFIG_DIR에 설정된 개인 k9s 설정 디렉터리는 쓸 수 없습니다: %s. %s", flag, u, again)
		}
	}
	for _, d := range broadDirs(p) {
		if within(dir, d) {
			return "", fmt.Errorf("%s 값으로 쓸 수 없는 디렉터리입니다: %s. dkctl이 config.yaml과 k9s 하위 디렉터리를 만들므로 k9s 전용 새 디렉터리를 지정하세요", flag, dir)
		}
	}
	if err := checkInsideDkctlHome(p, flag, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// dkctlHomeEntries are the top-level entries of the dkctl home that hold
// dkctl's own data or state (personal overrides, the standard checkout and
// state, caches, logs, the kubectl shim, the dkctl kubeconfig and its lock,
// the user config). A k9s config dir must not be placed in or over them.
var dkctlHomeEntries = map[string]bool{
	"overrides": true, "standard": true, "cache": true, "logs": true, "bin": true,
	"kubeconfig": true, "config.yaml": true,
}

// checkInsideDkctlHome refuses a k9s config dir inside the dkctl home
// unless it is the default k9s dir, or a new, empty or dkctl-managed
// directory outside the entries dkctl keeps there.
func checkInsideDkctlHome(p home.Paths, flag, dir string) error {
	if p.Root == "" || !within(p.Root, dir) || sameDir(dir, p.K9sDir()) {
		return nil
	}
	refuse := func(why string) error {
		return fmt.Errorf("%s 값으로 쓸 수 없는 디렉터리입니다: %s. %s. 기본 k9s 디렉터리를 쓰거나 k9s 전용 새 디렉터리를 지정하세요(기본 k9s 디렉터리: %s)", flag, dir, why, p.K9sDir())
	}
	rel, err := filepath.Rel(canonical(p.Root), canonical(dir))
	if err != nil {
		return refuse("dkctl 홈 안의 경로입니다")
	}
	top := strings.SplitN(filepath.ToSlash(rel), "/", 2)[0] // canonical folds case where needed
	if top == "k9s" || dkctlHomeEntries[top] || strings.HasPrefix(top, "kubeconfig") {
		return refuse("dkctl 홈 안에서 dkctl이 다른 데이터(개인 오버라이드, 표준 설정, 캐시, 로그, kubectl shim, kubeconfig, 기본 k9s 설정)를 두는 경로입니다")
	}
	if unmanagedK9sDir(dir) {
		return refuse("dkctl 홈 안에서는 비어 있거나 dkctl이 관리하는 디렉터리만 쓸 수 있습니다")
	}
	if fi, err := os.Stat(dir); err == nil && !fi.IsDir() {
		return refuse("디렉터리가 아닙니다")
	}
	return nil
}

// sameDir reports whether a and b name the same directory (see canonical).
func sameDir(a, b string) bool { return canonical(a) == canonical(b) }

// userK9sConfigDir returns the K9S_CONFIG_DIR the user set, or "" when it
// is unset or was set by a dkctl tui parent process (a shell or plugin
// started from k9s inherits K9S_CONFIG_DIR together with dkctl's
// K9S_LOGS_DIR). Call it before prepareEnv replaces the variable.
func userK9sConfigDir(p home.Paths) string {
	v := os.Getenv("K9S_CONFIG_DIR")
	if v == "" {
		return ""
	}
	if logs := os.Getenv("K9S_LOGS_DIR"); logs != "" && filepath.Clean(logs) == filepath.Clean(p.LogsK9sDir()) {
		return ""
	}
	if filepath.Clean(v) == filepath.Clean(p.K9sDir()) {
		return ""
	}
	return v
}

// broadDirs are directories that must not become the k9s config dir,
// nor any of their parents: the user home, the dkctl home (its config.yaml
// is dkctl's own), the XDG config root, the parent of every k9s default
// directory, and the user data, state and cache roots that other programs
// share (on every OS, since XDG_* and a macOS-style layout can be used
// anywhere).
func broadDirs(p home.Paths) []string {
	var dirs []string
	if p.Root != "" {
		dirs = append(dirs, p.Root)
	}
	if uh := home.UserHome(); uh != "" {
		dirs = append(dirs, uh, filepath.Join(uh, ".config"),
			filepath.Join(uh, ".local", "share"), filepath.Join(uh, ".local", "state"),
			filepath.Join(uh, ".cache"),
			filepath.Join(uh, "Library", "Application Support"), filepath.Join(uh, "Library", "Caches"))
	}
	for _, env := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "APPDATA", "LOCALAPPDATA"} {
		if v := os.Getenv(env); v != "" {
			dirs = append(dirs, v)
		}
	}
	for _, d := range k9sDefaultDirs() {
		dirs = append(dirs, filepath.Dir(d))
	}
	return dirs
}

// k9sDefaultDirs returns the k9s default configuration, data, state and
// cache directories of the running OS (spec M2 table), including the
// XDG_* overrides k9s honours.
func k9sDefaultDirs() []string {
	var dirs []string
	add := func(elem ...string) {
		if elem[0] != "" {
			dirs = append(dirs, filepath.Join(append(elem, "k9s")...))
		}
	}
	for _, env := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		add(os.Getenv(env))
	}
	uh := home.UserHome()
	if uh != "" {
		add(uh, ".config")
	}
	switch runtime.GOOS {
	case "windows":
		add(os.Getenv("LOCALAPPDATA"))
		add(os.Getenv("APPDATA"))
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			add(v, "cache")
		}
	case "darwin":
		if uh != "" {
			add(uh, ".local", "share")
			add(uh, ".local", "state")
			add(uh, ".cache")
			add(uh, "Library", "Application Support")
			add(uh, "Library", "Caches")
		}
	default:
		if uh != "" {
			add(uh, ".local", "share")
			add(uh, ".local", "state")
			add(uh, ".cache")
		}
	}
	return dirs
}

// within reports whether p is root or inside it. Paths are compared after
// resolving symlinks of their existing parts, case-insensitively on
// Windows and macOS (default file systems).
func within(root, p string) bool {
	root, p = canonical(root), canonical(p)
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// canonical cleans p, resolves symlinks in its longest existing prefix and
// folds case where the default file system is case-insensitive.
func canonical(p string) string {
	p = filepath.Clean(p)
	rest := ""
	cur := p
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			p = filepath.Join(r, rest)
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		p = strings.ToLower(p)
	}
	return p
}

// unmanagedK9sDir reports whether dir is a non-empty directory that dkctl
// has not managed before: it has no .dkctl-managed.json and no config.yaml
// carrying the forced keys dkctl always writes.
func unmanagedK9sDir(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) == 0 {
		return false
	}
	if _, err := os.Lstat(filepath.Join(dir, k9scfg.ManifestFile)); err == nil {
		return false
	}
	bb, err := os.ReadFile(filepath.Join(dir, k9scfg.ConfigFile))
	if err != nil {
		return true
	}
	doc, err := k9scfg.ParseYAMLMap(bb)
	if err != nil {
		return true
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return k9scfg.ApplyForcedKeys(doc)
}
