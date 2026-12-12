// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package kubectlx

import (
	"os"
	"runtime"
	"strings"
)

// caseInsensitiveEnv reports whether environment keys are case-insensitive
// on this OS (Windows). It is a variable so tests can exercise both modes.
var caseInsensitiveEnv = runtime.GOOS == "windows"

func keyEqual(a, b string) bool {
	if caseInsensitiveEnv {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func splitEnv(e string) (string, string) {
	// On Windows, entries like "=C:=C:\\" start with '=': keep them opaque.
	i := strings.IndexByte(e[min(1, len(e)):], '=')
	if i < 0 {
		return e, ""
	}
	i += min(1, len(e))
	return e[:i], e[i+1:]
}

// EnvGet returns the value of key in env and whether it is present.
func EnvGet(env []string, key string) (string, bool) {
	for _, e := range env {
		k, v := splitEnv(e)
		if keyEqual(k, key) {
			return v, true
		}
	}
	return "", false
}

// EnvSet sets key=value in env. Existing entries for key are replaced by a
// single entry; on Windows matching is case-insensitive and the first
// existing key spelling is kept.
func EnvSet(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	name := ""
	for _, e := range env {
		k, _ := splitEnv(e)
		if keyEqual(k, key) {
			if name == "" {
				name = k
			}
			continue
		}
		out = append(out, e)
	}
	if name == "" {
		name = key
	}
	return append(out, name+"="+value)
}

// EnvUnset removes key from env.
func EnvUnset(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		k, _ := splitEnv(e)
		if keyEqual(k, key) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// EnvPrependPath puts dir at the front of PATH. On Windows, when both Path
// and PATH exist they are merged (in order of appearance) into one entry
// under the first existing key name. dir is not duplicated if already first.
func EnvPrependPath(env []string, dir string) []string {
	sep := string(os.PathListSeparator)
	var parts []string
	for _, e := range env {
		k, v := splitEnv(e)
		if keyEqual(k, "PATH") && v != "" {
			parts = append(parts, v)
		}
	}
	cur := strings.Join(parts, sep)
	if cur == "" {
		return EnvSet(env, "PATH", dir)
	}
	first := cur
	if i := strings.Index(cur, sep); i >= 0 {
		first = cur[:i]
	}
	if samePath(first, dir) {
		return EnvSet(env, "PATH", cur)
	}
	return EnvSet(env, "PATH", dir+sep+cur)
}

func samePath(a, b string) bool {
	if caseInsensitiveEnv {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// SetProcessPathPrepend applies EnvPrependPath to the current process.
func SetProcessPathPrepend(dir string) {
	env := EnvPrependPath(os.Environ(), dir)
	v, _ := EnvGet(env, "PATH")
	_ = os.Setenv("PATH", v)
}
