// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package catalog

import (
	"regexp"
	"strings"
)

// YAMLErrorText turns an error of sigs.k8s.io/yaml or yaml.v3 into Korean
// text for a user editing a YAML file: the JSON and Go wording the
// decoders use ("error converting YAML to JSON", "Go struct field") is
// dropped, and line numbers read "N번째 줄". Several problems are joined
// with "; ".
func YAMLErrorText(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	fromYAML := false
	for changed := true; changed; {
		changed = false
		for _, p := range []string{"error converting YAML to JSON: ", "error unmarshaling JSON: ", "while decoding JSON: ", "json: ", "yaml: "} {
			if strings.HasPrefix(msg, p) {
				msg, changed = strings.TrimPrefix(msg, p), true
				fromYAML = fromYAML || p == "yaml: "
			}
		}
	}
	if rest, ok := strings.CutPrefix(msg, "unmarshal errors:"); ok {
		var out []string
		for _, l := range strings.Split(rest, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				out = append(out, yamlLine(l))
			}
		}
		return strings.Join(out, "; ")
	}
	if out := yamlLine(msg); out != msg || !fromYAML {
		return out
	}
	return "YAML 문법 오류(" + msg + ")"
}

var (
	lineRE      = regexp.MustCompile(`^line (\d+): (.*)$`)
	dupSetRE    = regexp.MustCompile(`^key (".*") already set in map$`)
	dupDefRE    = regexp.MustCompile(`^mapping key (".*") already defined at line (\d+)$`)
	unknownRE   = regexp.MustCompile(`^unknown field (".*")$`)
	notFoundRE  = regexp.MustCompile(`^field (\S+) not found in type \S+$`)
	structTypRE = regexp.MustCompile(`^cannot unmarshal (\S+) into Go struct field (\S+) of type (\S+)$`)
	valueTypRE  = regexp.MustCompile(`^cannot unmarshal (\S+) into Go value of type (\S+)$`)
	v3TypRE     = regexp.MustCompile(`^cannot unmarshal (!!\w+)(?: .*)? into (\S+)$`)
)

// yamlLine translates one decoder message, with an optional "line N: "
// prefix.
func yamlLine(msg string) string {
	prefix := ""
	if m := lineRE.FindStringSubmatch(msg); m != nil {
		prefix, msg = m[1]+"번째 줄: ", m[2]
	}
	switch {
	case dupSetRE.MatchString(msg):
		m := dupSetRE.FindStringSubmatch(msg)
		return prefix + "중복된 키: " + m[1]
	case dupDefRE.MatchString(msg):
		m := dupDefRE.FindStringSubmatch(msg)
		return prefix + "중복된 키: " + m[1] + " (처음 정의: " + m[2] + "번째 줄)"
	case unknownRE.MatchString(msg):
		return prefix + "알 수 없는 키 " + unknownRE.FindStringSubmatch(msg)[1]
	case notFoundRE.MatchString(msg):
		return prefix + "알 수 없는 키 \"" + notFoundRE.FindStringSubmatch(msg)[1] + "\""
	case structTypRE.MatchString(msg):
		m := structTypRE.FindStringSubmatch(msg)
		field := m[2]
		if i := strings.Index(field, "."); i >= 0 {
			field = field[i+1:] // drop the Go type name
		}
		return prefix + field + ": " + wantKind(m[3]) + "(현재: " + kindName(m[1]) + ")"
	case valueTypRE.MatchString(msg):
		m := valueTypRE.FindStringSubmatch(msg)
		return prefix + "값의 형식이 맞지 않습니다: " + wantKind(m[2]) + "(현재: " + kindName(m[1]) + ")"
	case v3TypRE.MatchString(msg):
		m := v3TypRE.FindStringSubmatch(msg)
		return prefix + "값의 형식이 맞지 않습니다: " + wantKind(m[2]) + "(현재: " + kindName(m[1]) + ")"
	}
	if prefix != "" {
		return prefix + "YAML 문법 오류(" + msg + ")"
	}
	return msg
}

// kindName names a JSON or YAML value kind.
func kindName(k string) string {
	switch k {
	case "array", "!!seq":
		return "목록"
	case "object", "!!map":
		return "맵"
	case "number", "!!int", "!!float":
		return "숫자"
	case "string", "!!str":
		return "문자열"
	case "bool", "!!bool":
		return "true/false"
	case "!!null":
		return "빈 값"
	}
	return k
}

// wantKind says which kind a Go type expects, as a whole phrase so that no
// particle follows a variable word.
func wantKind(goType string) string {
	switch {
	case goType == "string":
		return "문자열이어야 합니다"
	case goType == "bool":
		return "true 또는 false여야 합니다"
	case strings.HasPrefix(goType, "int"), strings.HasPrefix(goType, "uint"), strings.HasPrefix(goType, "float"):
		return "숫자여야 합니다"
	case strings.HasPrefix(goType, "[]"):
		return "목록이어야 합니다"
	}
	return "맵이어야 합니다"
}
