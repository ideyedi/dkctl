// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package k9scfg

import (
	"bytes"
	"errors"
	"fmt"

	"go.yaml.in/yaml/v3"
)

// k9s reads its files with go.yaml.in/yaml/v3 (YAML 1.2 resolution), so
// dkctl parses and emits them with the same library. A YAML 1.1 parser would
// turn `no`, `y`, `on` into booleans and `0755` into 493 before k9s ever
// sees them.
//
// Documents are converted to plain Go values (map[string]any, []any,
// string, bool, nil) so that they can be merged and inspected. Every other
// scalar (ints, floats, timestamps, custom tags) is kept as a rawScalar that
// is emitted with its original text, so `0755`, `1e3` or `1.10` are written
// back verbatim and keep the meaning k9s gives them (an args entry `0755`
// stays the string "0755" when k9s decodes it into a string).

// rawScalar is a scalar that dkctl does not interpret; it is emitted exactly
// as it was read.
type rawScalar struct {
	tag   string
	value string
	style yaml.Style
}

// MarshalYAML implements yaml.Marshaler.
func (r rawScalar) MarshalYAML() (any, error) {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: r.tag, Value: r.value, Style: r.style}, nil
}

// parseMap parses a YAML document whose root must be a mapping (or empty).
func parseMap(bb []byte) (map[string]any, error) {
	doc := map[string]any{}
	if len(bytes.TrimSpace(bb)) == 0 {
		return doc, nil
	}
	// Decode once into plain values first: this applies yaml.v3's own checks
	// (duplicate keys, excessive aliasing, invalid merges) exactly as k9s
	// would hit them.
	var probe any
	if err := yaml.Unmarshal(bb, &probe); err != nil {
		return nil, err
	}
	var root yaml.Node
	if err := yaml.Unmarshal(bb, &root); err != nil {
		return nil, err
	}
	v, err := nodeValue(&root)
	if err != nil {
		return nil, err
	}
	switch t := v.(type) {
	case nil:
		return doc, nil
	case map[string]any:
		return t, nil
	default:
		return nil, errors.New("최상위 값이 맵이 아닙니다")
	}
}

// nodeValue converts a yaml.v3 node into a plain Go value.
func nodeValue(n *yaml.Node) (any, error) {
	switch n.Kind {
	case 0:
		return nil, nil
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return nodeValue(n.Content[0])
	case yaml.AliasNode:
		if n.Alias == nil {
			return nil, errors.New("알 수 없는 앵커를 참조합니다")
		}
		return nodeValue(n.Alias)
	case yaml.ScalarNode:
		return scalarValue(n)
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := nodeValue(c)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.MappingNode:
		return mappingValue(n)
	default:
		return nil, fmt.Errorf("지원하지 않는 YAML 노드 종류 %d", n.Kind)
	}
}

func scalarValue(n *yaml.Node) (any, error) {
	switch n.ShortTag() {
	case "!!str":
		return n.Value, nil
	case "!!null":
		return nil, nil
	case "!!bool":
		var b bool
		if err := n.Decode(&b); err != nil {
			return nil, err
		}
		return b, nil
	default:
		return rawScalar{tag: n.Tag, value: n.Value, style: n.Style}, nil
	}
}

// mappingValue converts a mapping. Keys become their scalar text; merge keys
// (<<) are expanded with explicit keys taking precedence and earlier merge
// sources winning over later ones, as in yaml.v3.
func mappingValue(n *yaml.Node) (map[string]any, error) {
	out := make(map[string]any, len(n.Content)/2)
	merged := map[string]any{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := resolveAlias(n.Content[i]), n.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("맵 키는 스칼라여야 합니다(줄 %d)", k.Line)
		}
		if k.ShortTag() == "!!merge" {
			if err := mergeInto(merged, v); err != nil {
				return nil, err
			}
			continue
		}
		val, err := nodeValue(v)
		if err != nil {
			return nil, err
		}
		out[k.Value] = val
	}
	for k, v := range merged {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	return out, nil
}

func mergeInto(dst map[string]any, v *yaml.Node) error {
	v = resolveAlias(v)
	switch v.Kind {
	case yaml.MappingNode:
		m, err := mappingValue(v)
		if err != nil {
			return err
		}
		for k, val := range m {
			if _, ok := dst[k]; !ok {
				dst[k] = val
			}
		}
		return nil
	case yaml.SequenceNode:
		for _, c := range v.Content {
			c = resolveAlias(c)
			if c.Kind != yaml.MappingNode {
				return fmt.Errorf("병합 키(<<)의 값은 맵이어야 합니다(줄 %d)", c.Line)
			}
			if err := mergeInto(dst, c); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("병합 키(<<)의 값은 맵이어야 합니다(줄 %d)", v.Line)
	}
}

func resolveAlias(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}

// marshal emits doc as YAML with yaml.v3 (map keys sorted, 2-space indent).
func marshal(doc map[string]any) ([]byte, error) {
	if doc == nil {
		doc = map[string]any{}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// validYAML reports whether bb parses as YAML with yaml.v3.
func validYAML(bb []byte) error {
	var probe any
	return yaml.Unmarshal(bb, &probe)
}

// ParseYAMLMap parses a k9s YAML document the way k9s does (yaml.v3, YAML
// 1.2 resolution). The root must be a mapping; an empty document yields an
// empty map. Standard validation uses it so that it checks the same values
// k9s will read.
func ParseYAMLMap(bb []byte) (map[string]any, error) { return parseMap(bb) }

// MarshalYAML emits a document produced by ParseYAMLMap, keeping scalars
// dkctl does not interpret verbatim.
func MarshalYAML(doc map[string]any) ([]byte, error) { return marshal(doc) }
