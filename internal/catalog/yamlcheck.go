// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package catalog

import (
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"

	yaml3 "go.yaml.in/yaml/v3"
)

// maxShapeProblems caps the problems checkShape reports for one file.
const maxShapeProblems = 20

// checkShape explains why yaml.UnmarshalStrict rejected the YAML document
// data for the json-tagged Go type of v (a pointer to struct): unknown
// keys, keys given twice and values of the wrong kind are reported with
// their line and the path of the value, list items named by their "name"
// key ("clusters[1](beta).region"). sigs.k8s.io/yaml decodes through JSON
// and loses both. It is only called after the decoder failed and never
// decides acceptance. It returns nil when data is not valid YAML for
// yaml.v3 (the decoder message then stands) or nothing is found.
//
// It follows the decoder so that it does not blame accepted values next
// to the real problem: keys match field names case-insensitively, scalars
// are accepted for string fields, and integral numbers (1, 0x1, 1.0, 1e0)
// for integer fields. The content of an alias is not checked again, so a
// document with many aliases costs no more than its size.
func checkShape(data []byte, v any) []string {
	var doc yaml3.Node
	if err := yaml3.Unmarshal(data, &doc); err != nil || len(doc.Content) == 0 {
		return nil
	}
	c := &shapeChecker{}
	root := doc.Content[0]
	if t := resolveAlias(root); t.Kind != yaml3.MappingNode && !isNull(t) {
		c.add(t, "최상위는 키: 값 형식의 맵이어야 합니다(현재: %s)", nodeKind(t))
		return c.problems
	}
	c.check(root, root, reflect.TypeOf(v), "")
	return c.problems
}

type shapeChecker struct {
	problems []string
}

func (c *shapeChecker) add(n *yaml3.Node, format string, a ...any) {
	if len(c.problems) < maxShapeProblems {
		c.problems = append(c.problems, fmt.Sprintf("%d번째 줄: ", n.Line)+fmt.Sprintf(format, a...))
	}
}

// check checks n against t. path names n in messages ("" for the root);
// at gives the line of a kind error (the key of a mapping value, so that
// "clusters:" followed by a block on the next lines points at the key).
func (c *shapeChecker) check(n, at *yaml3.Node, t reflect.Type, path string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	alias := n.Kind == yaml3.AliasNode
	n = resolveAlias(n)
	if isNull(n) {
		return
	}
	switch t.Kind() {
	case reflect.String:
		if n.Kind != yaml3.ScalarNode {
			c.add(at, "%s: 문자열이어야 합니다(현재: %s)", path, nodeKind(n))
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if !isIntegral(n) {
			c.add(at, "%s: 정수여야 합니다(현재: %s)", path, nodeKind(n))
		}
	case reflect.Slice:
		if n.Kind != yaml3.SequenceNode {
			c.add(at, "%s: 목록이어야 합니다(현재: %s)", path, nodeKind(n))
			return
		}
		if alias {
			return
		}
		for i, item := range n.Content {
			c.check(item, item, t.Elem(), itemPath(path, i, item))
		}
	case reflect.Map, reflect.Struct:
		if n.Kind != yaml3.MappingNode {
			c.add(at, "%s: 키: 값 형식의 맵이어야 합니다(현재: %s)", path, nodeKind(n))
			return
		}
		if !alias {
			c.checkMapping(n, t, path)
		}
	}
}

// checkMapping checks the keys of the mapping n against the struct or map
// type t.
func (c *shapeChecker) checkMapping(n *yaml3.Node, t reflect.Type, path string) {
	var fields map[string]reflect.Type
	if t.Kind() == reflect.Struct {
		fields = jsonFields(t)
	}
	first := map[string]int{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, val := n.Content[i], n.Content[i+1]
		if k.ShortTag() == "!!merge" {
			continue // "<<: *anchor": checked by the decoder
		}
		name := joinPath(path, k.Value)
		if line, dup := first[k.Value]; dup {
			c.add(k, "중복된 키: %q (처음 정의: %d번째 줄)", name, line)
			continue
		}
		first[k.Value] = k.Line
		if fields == nil {
			c.check(val, k, t.Elem(), name)
			continue
		}
		ft, ok := lookupField(fields, k.Value)
		if !ok {
			hint := ""
			if s := similarKey(k.Value, fields); s != "" {
				hint = fmt.Sprintf(" (비슷한 키: %s)", s)
			}
			if path == "" {
				c.add(k, "알 수 없는 키 %q%s", k.Value, hint)
			} else {
				c.add(k, "%s: 알 수 없는 키 %q%s", path, k.Value, hint)
			}
			continue
		}
		c.check(val, k, ft, name)
	}
}

// jsonFields maps the json names of the exported fields of t to their
// types.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch name {
		case "-":
			continue
		case "":
			name = f.Name
		}
		out[name] = f.Type
	}
	return out
}

// lookupField finds the field named key like encoding/json does: an
// exact match first, then one that differs only in case.
func lookupField(fields map[string]reflect.Type, key string) (reflect.Type, bool) {
	if t, ok := fields[key]; ok {
		return t, true
	}
	for name, t := range fields {
		if strings.EqualFold(name, key) {
			return t, true
		}
	}
	return nil, false
}

// isIntegral reports whether n decodes into an integer field: a YAML
// integer, or a float without a fraction (sigs.k8s.io/yaml passes 1.0 and
// 1e0 to encoding/json as numbers it accepts).
func isIntegral(n *yaml3.Node) bool {
	if n.Kind != yaml3.ScalarNode {
		return false
	}
	switch n.ShortTag() {
	case "!!int":
		return true
	case "!!float":
		var f float64
		return n.Decode(&f) == nil && f == math.Trunc(f) && math.Abs(f) < 1<<63
	}
	return false
}

// similarKey returns the known key closest to key (case or at most two
// edits apart), or "".
func similarKey(key string, fields map[string]reflect.Type) string {
	best, bestD := "", 3
	for f := range fields {
		d := editDistance(strings.ToLower(key), strings.ToLower(f))
		if d < bestD || (d == bestD && f < best) {
			best, bestD = f, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// itemPath names item i of the list at path: "clusters[1](beta)" when the
// item is a mapping with a scalar name.
func itemPath(path string, i int, item *yaml3.Node) string {
	p := path + "[" + strconv.Itoa(i) + "]"
	if m := resolveAlias(item); m.Kind == yaml3.MappingNode {
		for j := 0; j+1 < len(m.Content); j += 2 {
			if m.Content[j].Value == "name" && m.Content[j+1].Kind == yaml3.ScalarNode && m.Content[j+1].Value != "" {
				return p + "(" + m.Content[j+1].Value + ")"
			}
		}
	}
	return p
}

func isNull(n *yaml3.Node) bool {
	return n.Kind == yaml3.ScalarNode && n.ShortTag() == "!!null"
}

// resolveAlias returns the node an alias refers to (n otherwise).
func resolveAlias(n *yaml3.Node) *yaml3.Node {
	for n != nil && n.Kind == yaml3.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}

// nodeKind names the kind of a YAML value for messages.
func nodeKind(n *yaml3.Node) string {
	switch n.Kind {
	case yaml3.MappingNode:
		return "맵"
	case yaml3.SequenceNode:
		return "목록"
	}
	// A scalar may be a URL with credentials (standard: https://u:tok@…).
	return fmt.Sprintf("값 %q", RedactURL(n.Value))
}
