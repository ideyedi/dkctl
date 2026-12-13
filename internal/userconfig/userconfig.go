// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package userconfig loads and saves the user settings ~/.dkctl/config.yaml
// and resolves the AWS profiles a cluster uses.
package userconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	yaml3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"

	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
)

// Kind is the kind of config.yaml.
const Kind = "UserConfig"

// UserConfig is ~/.dkctl/config.yaml.
type UserConfig struct {
	APIVersion string `json:"apiVersion" yaml:"apiVersion"`
	Kind       string `json:"kind" yaml:"kind"`
	// Standard pins the standard repository and ref (empty = build default).
	Standard StandardRef `json:"standard" yaml:"standard"`
	// Profiles maps cluster names to personal AWS profile names.
	Profiles map[string]ProfileOverride `json:"profiles,omitempty" yaml:"profiles,omitempty"`
}

// StandardRef selects the standard repository and ref.
type StandardRef struct {
	Repo string `json:"repo" yaml:"repo"`
	Ref  string `json:"ref" yaml:"ref"`
}

// ProfileOverride replaces the catalog AWS profiles of one cluster.
type ProfileOverride struct {
	RO string `json:"ro,omitempty" yaml:"ro,omitempty"`
	RW string `json:"rw,omitempty" yaml:"rw,omitempty"`
}

// New returns an empty user configuration.
func New() *UserConfig {
	return &UserConfig{APIVersion: catalog.APIVersion, Kind: Kind}
}

// Parse strictly parses config.yaml content. Errors start with
// "config.yaml: ".
func Parse(data []byte) (*UserConfig, error) {
	cfg, err := parse(data)
	if err != nil {
		return nil, fmt.Errorf("config.yaml: %w", err)
	}
	return cfg, nil
}

// parse is Parse without the file name in errors. config.yaml is checked
// as a YAML document (yaml.v3) so that every error names its line: syntax
// errors, unknown and duplicate keys and values of the wrong kind.
func parse(data []byte) (*UserConfig, error) {
	var doc yaml3.Node
	if err := yaml3.Unmarshal(data, &doc); err != nil {
		return nil, errors.New(catalog.YAMLErrorText(err))
	}
	if len(doc.Content) > 0 {
		root := resolveAlias(doc.Content[0])
		if root.Kind != yaml3.MappingNode && !isNull(root) {
			return nil, fmt.Errorf("%d번째 줄: 최상위는 키: 값 형식의 맵이어야 합니다", root.Line)
		}
		if err := checkKeys(root, userConfigKeys, ""); err != nil {
			return nil, err
		}
	}
	cfg := New()
	dec := yaml3.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, errors.New(catalog.YAMLErrorText(err))
	}
	if cfg.APIVersion == "" {
		cfg.APIVersion = catalog.APIVersion
	}
	if cfg.Kind == "" {
		cfg.Kind = Kind
	}
	if cfg.APIVersion != catalog.APIVersion || cfg.Kind != Kind {
		return nil, fmt.Errorf("apiVersion/kind 값이 올바르지 않습니다: %s/%s (필요: %s/%s)",
			cfg.APIVersion, cfg.Kind, catalog.APIVersion, Kind)
	}
	return cfg, nil
}

// keySchema lists the keys allowed in a config.yaml mapping. A nil
// *keySchema value is a leaf (a string); any applies to every key
// (profiles.<name>).
type keySchema struct {
	keys map[string]*keySchema
	any  *keySchema
}

var userConfigKeys = &keySchema{keys: map[string]*keySchema{
	"apiVersion": nil,
	"kind":       nil,
	"standard":   {keys: map[string]*keySchema{"repo": nil, "ref": nil}},
	"profiles":   {any: &keySchema{keys: map[string]*keySchema{"ro": nil, "rw": nil}}},
}}

// checkKeys checks the mapping n against s: unknown keys, keys given
// twice and values of the wrong kind, each with its line.
func checkKeys(n *yaml3.Node, s *keySchema, prefix string) error {
	n = resolveAlias(n)
	if isNull(n) {
		return nil
	}
	first := map[string]int{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], resolveAlias(n.Content[i+1])
		name := prefix + k.Value
		if line, dup := first[k.Value]; dup {
			return fmt.Errorf("%d번째 줄: 중복된 키: %q (처음 정의: %d번째 줄)", k.Line, name, line)
		}
		first[k.Value] = k.Line
		sub, ok := s.any, s.any != nil
		if !ok {
			sub, ok = s.keys[k.Value]
		}
		if !ok {
			return fmt.Errorf("%d번째 줄: 알 수 없는 키 %q", k.Line, name)
		}
		switch {
		case sub == nil && v.Kind != yaml3.ScalarNode:
			return fmt.Errorf("%d번째 줄: %s: 문자열이어야 합니다(현재: %s)", v.Line, name, nodeKind(v))
		case sub != nil && v.Kind != yaml3.MappingNode && !isNull(v):
			return fmt.Errorf("%d번째 줄: %s: 키: 값 형식의 맵이어야 합니다(현재: %s)", v.Line, name, nodeKind(v))
		case sub != nil:
			if err := checkKeys(v, sub, name+"."); err != nil {
				return err
			}
		}
	}
	return nil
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
	return fmt.Sprintf("값 %q", catalog.RedactURL(n.Value))
}

// resolveAlias returns the node an alias refers to (n otherwise).
func resolveAlias(n *yaml3.Node) *yaml3.Node {
	for n != nil && n.Kind == yaml3.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}

// Load reads path. A missing file yields an empty configuration.
func Load(path string) (*UserConfig, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return New(), nil
	}
	if err != nil {
		return nil, err
	}
	cfg, err := parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// LoadFrom reads the configuration of the dkctl home p.
func LoadFrom(p home.Paths) (*UserConfig, error) { return Load(p.UserConfig()) }

// Save writes cfg atomically with 0600 permissions.
func Save(path string, cfg *UserConfig) error {
	if cfg.APIVersion == "" {
		cfg.APIVersion = catalog.APIVersion
	}
	if cfg.Kind == "" {
		cfg.Kind = Kind
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, data, home.FilePerm)
}

// SaveTo writes cfg to the dkctl home p.
func SaveTo(p home.Paths, cfg *UserConfig) error { return Save(p.UserConfig(), cfg) }

// SetStandardSource sets standard.repo and standard.ref of the config.yaml
// at path (both empty for --unpin) and leaves everything else as the user
// wrote it: other keys, their order and comments. The file is created
// when missing and written atomically with 0600 permissions.
//
// Values are replaced by new nodes, never edited in place: a node may be
// an anchor (ref: &r main) that aliases elsewhere (ro: *r) refer to, and
// those must keep their value.
func SetStandardSource(path, repo, ref string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var doc yaml3.Node
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml3.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("%s: %s", path, catalog.YAMLErrorText(err))
		}
	}
	if len(doc.Content) == 0 || isNull(doc.Content[0]) {
		cfg := New()
		cfg.Standard = StandardRef{Repo: repo, Ref: ref}
		return Save(path, cfg)
	}
	root := doc.Content[0]
	if root.Kind != yaml3.MappingNode {
		return fmt.Errorf("%s: 최상위가 맵이 아닙니다", path)
	}
	std := detachValue(&doc, root, "standard")
	switch {
	case std == nil:
		std = &yaml3.Node{Kind: yaml3.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content, strNode("standard"), std)
	case isNull(std):
		fresh := &yaml3.Node{Kind: yaml3.MappingNode, Tag: "!!map", HeadComment: std.HeadComment, LineComment: std.LineComment, FootComment: std.FootComment}
		setValue(root, "standard", fresh)
		std = fresh
	case std.Kind != yaml3.MappingNode:
		return fmt.Errorf("%s: standard 값이 맵이 아닙니다", path)
	}
	setString(&doc, std, "repo", repo)
	setString(&doc, std, "ref", ref)
	var buf bytes.Buffer
	enc := yaml3.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if _, err := parse(buf.Bytes()); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return fsutil.WriteFileAtomic(path, buf.Bytes(), home.FilePerm)
}

func isNull(n *yaml3.Node) bool {
	return n.Kind == yaml3.ScalarNode && n.Tag == "!!null"
}

func strNode(v string) *yaml3.Node {
	return &yaml3.Node{Kind: yaml3.ScalarNode, Tag: "!!str", Value: v}
}

// mappingValue returns the value node of key in the mapping m (nil when
// absent).
func mappingValue(m *yaml3.Node, key string) *yaml3.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// setValue replaces the value node of key in the mapping m.
func setValue(m *yaml3.Node, key string, v *yaml3.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = v
			return
		}
	}
	m.Content = append(m.Content, strNode(key), v)
}

// detachValue returns the value of key in the mapping m (nil when absent)
// as a node that nothing else in doc shares, so that it can be edited: an
// alias is replaced by a copy of its target, and the anchor of an
// anchored value moves to a copy at its first alias.
func detachValue(doc, m *yaml3.Node, key string) *yaml3.Node {
	v := mappingValue(m, key)
	if v == nil {
		return nil
	}
	if v.Kind == yaml3.AliasNode && v.Alias != nil {
		c := deepCopy(resolveAlias(v))
		c.Anchor = ""
		c.HeadComment, c.LineComment, c.FootComment = v.HeadComment, v.LineComment, v.FootComment
		setValue(m, key, c)
		return c
	}
	moveAnchor(doc, v)
	return v
}

// moveAnchor drops the anchor of n. The aliases of n keep their value: the
// first one becomes an anchored copy of n, which the later ones (they
// refer to the anchor by name) then refer to.
func moveAnchor(doc, n *yaml3.Node) {
	if n.Anchor == "" {
		return
	}
	if a := firstAlias(doc, n); a != nil {
		c := deepCopy(n)
		c.HeadComment, c.LineComment, c.FootComment = a.HeadComment, a.LineComment, a.FootComment
		*a = *c
		if firstAlias(doc, n) == nil {
			a.Anchor = "" // it was the only alias
		}
	}
	n.Anchor = ""
}

// firstAlias returns the first alias of target in document order.
func firstAlias(n, target *yaml3.Node) *yaml3.Node {
	if n.Kind == yaml3.AliasNode && n.Alias == target {
		return n
	}
	for _, c := range n.Content {
		if a := firstAlias(c, target); a != nil {
			return a
		}
	}
	return nil
}

func deepCopy(n *yaml3.Node) *yaml3.Node {
	c := *n
	c.Content = nil
	for _, sub := range n.Content {
		c.Content = append(c.Content, deepCopy(sub))
	}
	return &c
}

// setString sets key of the mapping m to the string v with a new node,
// keeping the comments and the quoting of an existing value.
func setString(doc, m *yaml3.Node, key, v string) {
	old := mappingValue(m, key)
	if old == nil {
		m.Content = append(m.Content, strNode(key), strNode(v))
		return
	}
	moveAnchor(doc, old)
	n := strNode(v)
	n.HeadComment, n.LineComment, n.FootComment = old.HeadComment, old.LineComment, old.FootComment
	// A quoted empty value ("") was quoted only because it was empty;
	// block styles do not suit a one-line value. The encoder quotes a
	// plain value when it needs to.
	if old.Kind == yaml3.ScalarNode && old.Value != "" && old.Style&(yaml3.LiteralStyle|yaml3.FoldedStyle) == 0 {
		n.Style = old.Style
	}
	setValue(m, key, n)
}

// UnknownProfileClusters returns a message for every profiles entry of
// config.yaml that has no effect with the catalog cc: a cluster name the
// catalog does not have (often a typo) and an rw profile for a cluster
// without rw access.
func (cfg *UserConfig) UnknownProfileClusters(cc *catalog.ClusterCatalog) []string {
	if cfg == nil || cc == nil || len(cfg.Profiles) == 0 {
		return nil
	}
	names := make([]string, 0, len(cfg.Profiles))
	for n := range cfg.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	available := strings.Join(cc.Names(), ", ")
	if available == "" {
		available = "없음"
	}
	var out []string
	for _, n := range names {
		c := cc.Find(n)
		switch {
		case c == nil:
			out = append(out, fmt.Sprintf("config.yaml profiles에 있는 클러스터가 카탈로그에 없습니다: %q (사용 가능: %s)", n, available))
		case cfg.Profiles[n].RW != "" && !c.HasRW():
			out = append(out, fmt.Sprintf("config.yaml profiles.%s.rw는 쓰이지 않습니다. 카탈로그에 클러스터 %q의 rw 권한이 정의되어 있지 않습니다", n, n))
		}
	}
	return out
}

// ErrNoRW is returned when a cluster has no rw access in the catalog.
var ErrNoRW = errors.New("카탈로그에 쓰기(rw) 권한이 정의되지 않은 클러스터입니다")

// ResolveProfile returns the AWS profile for cluster c and mode: the user
// override first (profiles.<cluster>.<mode>), then the catalog default.
// rw is only available when the catalog defines it.
func (cfg *UserConfig) ResolveProfile(c catalog.Cluster, mode catalog.Mode) (string, error) {
	if mode == catalog.RW && !c.HasRW() {
		return "", fmt.Errorf("%s: %w", c.Name, ErrNoRW)
	}
	if cfg != nil {
		if o, ok := cfg.Profiles[c.Name]; ok {
			switch mode {
			case catalog.RO:
				if o.RO != "" {
					return o.RO, nil
				}
			case catalog.RW:
				if o.RW != "" {
					return o.RW, nil
				}
			}
		}
	}
	p := c.Profile(mode)
	if p == "" {
		return "", fmt.Errorf("%s: %s 프로필이 정의되지 않았습니다", c.Name, mode)
	}
	return p, nil
}

// Resolve returns the resolved profiles of every catalog cluster and the
// warnings for clusters whose ro and rw resolve to the same profile.
func (cfg *UserConfig) Resolve(cc *catalog.ClusterCatalog) (map[string]catalog.ResolvedProfiles, []string, error) {
	out := map[string]catalog.ResolvedProfiles{}
	var warnings []string
	if cc == nil {
		return out, nil, nil
	}
	for _, c := range cc.Clusters {
		var rp catalog.ResolvedProfiles
		var err error
		if rp.RO, err = cfg.ResolveProfile(c, catalog.RO); err != nil {
			return nil, nil, err
		}
		if c.HasRW() {
			if rp.RW, err = cfg.ResolveProfile(c, catalog.RW); err != nil {
				return nil, nil, err
			}
		}
		out[c.Name] = rp
		if w, same := SameProfileWarning(c.Name, rp); same {
			warnings = append(warnings, w)
		}
	}
	return out, warnings, nil
}

// SameProfileWarning reports (as a warning, not an error) when the ro and
// rw profiles of a cluster resolve to the same AWS profile.
func SameProfileWarning(cluster string, rp catalog.ResolvedProfiles) (string, bool) {
	if rp.RW == "" || rp.RO != rp.RW {
		return "", false
	}
	return fmt.Sprintf("경고: 클러스터 %s의 ro와 rw가 같은 AWS 프로필(%s)을 씁니다. 권한 분리가 되지 않습니다(~/.dkctl/config.yaml의 profiles 확인)", cluster, rp.RO), true
}
