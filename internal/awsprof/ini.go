// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package awsprof

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"strings"
)

// iniSection is one [section] of an AWS shared config/credentials file.
type iniSection struct {
	name   string
	fields map[string]string
}

// parseINI parses the subset of the INI dialect used by the AWS shared
// config and credentials files:
//   - "[name]" section headers (surrounding whitespace ignored);
//   - "key = value" (or "key=value") properties, keys lower-cased;
//   - full-line comments starting with '#' or ';';
//   - indented lines following "key =" are sub-properties (e.g. the s3 or
//     services blocks) and are ignored because dkctl never needs them.
//
// Later duplicate keys in the same section win, like in the SDK.
func parseINI(data string) []iniSection {
	var out []iniSection
	var cur *iniSection
	sc := bufio.NewScanner(strings.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		raw := sc.Text()
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			end := strings.Index(line, "]")
			if end < 0 {
				cur = nil
				continue
			}
			name := strings.TrimSpace(line[1:end])
			out = append(out, iniSection{name: name, fields: map[string]string{}})
			cur = &out[len(out)-1]
			continue
		}
		if cur == nil {
			continue
		}
		// Indented continuation / nested sub-property: ignore.
		if raw != "" && (raw[0] == ' ' || raw[0] == '\t') {
			continue
		}
		eq := strings.IndexAny(line, "=")
		if eq < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:eq]))
		val := strings.TrimSpace(line[eq+1:])
		// Inline comments are only recognised when preceded by whitespace.
		for _, c := range []string{" #", "\t#", " ;", "\t;"} {
			if i := strings.Index(val, c); i >= 0 {
				val = strings.TrimSpace(val[:i])
			}
		}
		if key != "" {
			cur.fields[key] = val
		}
	}
	return out
}

func readINIFile(path string) ([]iniSection, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return parseINI(string(b)), nil
}
