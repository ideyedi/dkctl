// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/ideyedi/dkctl/internal/catalog"
)

// SecurityHeader starts the dangerous-change block (6.2.2 step 8).
const SecurityHeader = "[보안 확인 필요]"

// commandSpec is what a plugin or hotkey runs, including every field of
// a k9s plugin that changes which commands are executed or how: command,
// args, pipes (each one a command k9s runs and feeds the output to), input
// defaults (substituted into args as $INPUT_*), background, confirm and
// dangerous (dangerous plugins are hidden in read-only mode).
type commandSpec struct {
	Command    string
	Args       []string
	Pipes      []string
	Inputs     []string // "name=default"
	Background string
	Confirm    string
	Dangerous  string
}

func (c commandSpec) String() string {
	parts := []string{"command: " + c.Command}
	if len(c.Args) > 0 {
		parts = append(parts, fmt.Sprintf("args: [%s]", strings.Join(c.Args, " ")))
	}
	if len(c.Pipes) > 0 {
		parts = append(parts, fmt.Sprintf("pipes: [%s]", strings.Join(c.Pipes, " | ")))
	}
	if len(c.Inputs) > 0 {
		parts = append(parts, fmt.Sprintf("inputs: [%s]", strings.Join(c.Inputs, " ")))
	}
	for _, f := range []struct{ name, v string }{{"background", c.Background}, {"confirm", c.Confirm}, {"dangerous", c.Dangerous}} {
		if f.v != "" {
			parts = append(parts, f.name+": "+f.v)
		}
	}
	return strings.Join(parts, ", ")
}

// stringList renders a YAML sequence as strings (nil when v is not one).
func stringList(v any) []string {
	items, ok := v.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, a := range items {
		out = append(out, fmt.Sprint(a))
	}
	return out
}

// scalar renders a scalar field ("" when absent).
func scalar(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// pluginSpec extracts the commandSpec of one plugin or hotkey entry.
func pluginSpec(e map[string]any) commandSpec {
	spec := commandSpec{
		Args:       stringList(e["args"]),
		Pipes:      stringList(e["pipes"]),
		Background: scalar(e["background"]),
		Confirm:    scalar(e["confirm"]),
		Dangerous:  scalar(e["dangerous"]),
	}
	spec.Command, _ = e["command"].(string)
	if inputs, ok := e["inputs"].([]any); ok {
		for _, raw := range inputs {
			in, _ := raw.(map[string]any)
			if in == nil {
				spec.Inputs = append(spec.Inputs, fmt.Sprint(raw))
				continue
			}
			spec.Inputs = append(spec.Inputs, scalar(in["name"])+"="+scalar(in["default"]))
		}
	}
	return spec
}

// collectCommands reads every plugin and hotkey definition of the k9s/ tree
// under dir. Keys are "<scope>plugins/<name>" or "<scope>hotkeys/<name>"
// where scope is "" (global) or "clusters/<c>/". Unreadable files are
// skipped (validation reports them).
func collectCommands(dir string, files map[string]string) (plugins, hotkeys map[string]commandSpec) {
	plugins, hotkeys = map[string]commandSpec{}, map[string]commandSpec{}
	for rel := range files {
		if !strings.HasPrefix(rel, K9sDirName+"/") {
			continue
		}
		krel := strings.TrimPrefix(rel, K9sDirName+"/")
		kind, topKey, ok := k9sKind(krel)
		if !ok || (kind != "plugins" && kind != "hotkeys") {
			continue
		}
		scope := ""
		if parts := strings.Split(krel, "/"); parts[0] == "clusters" {
			scope = "clusters/" + parts[1] + "/"
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		doc, err := readYAMLMap(data)
		if err != nil || doc == nil {
			continue
		}
		entries, _ := doc[topKey].(map[string]any)
		for name, raw := range entries {
			e, _ := raw.(map[string]any)
			if e == nil {
				continue
			}
			spec := pluginSpec(e)
			if kind == "plugins" {
				plugins[scope+"plugins/"+name] = spec
			} else {
				hotkeys[scope+"hotkeys/"+name] = spec
			}
		}
	}
	return plugins, hotkeys
}

// tree is a standard repository snapshot used for comparisons.
type tree struct {
	Dir     string
	Files   map[string]string
	Catalog *catalog.ClusterCatalog
	Commit  string
}

// dangerousChanges lists the security-relevant differences from old to
// cur (6.2.2 step 8). It returns nil when there is no previous tree.
func dangerousChanges(old, cur *tree) []string {
	if old == nil || cur == nil {
		return nil
	}
	var out []string
	if cur.Catalog != nil {
		for _, c := range cur.Catalog.Clusters {
			var prev *catalog.Cluster
			if old.Catalog != nil {
				prev = old.Catalog.Find(c.Name)
			}
			if prev == nil {
				out = append(out, fmt.Sprintf("클러스터 추가: %s (endpoint %s, accountId %s)", c.Name, RedactURL(c.Endpoint), c.AccountID))
				continue
			}
			if prev.Endpoint != c.Endpoint {
				out = append(out, fmt.Sprintf("클러스터 %s: endpoint 변경 (%s → %s)", c.Name, RedactURL(prev.Endpoint), RedactURL(c.Endpoint)))
			}
			if prev.CertificateAuthorityData != c.CertificateAuthorityData {
				out = append(out, fmt.Sprintf("클러스터 %s: certificateAuthorityData 변경", c.Name))
			}
			if prev.AccountID != c.AccountID {
				out = append(out, fmt.Sprintf("클러스터 %s: accountId 변경 (%s → %s)", c.Name, prev.AccountID, c.AccountID))
			}
		}
	}
	op, oh := collectCommands(old.Dir, old.Files)
	np, nh := collectCommands(cur.Dir, cur.Files)
	out = append(out, commandChanges("플러그인", op, np)...)
	out = append(out, commandChanges("핫키", oh, nh)...)
	return out
}

func commandChanges(label string, old, cur map[string]commandSpec) []string {
	keys := make([]string, 0, len(cur))
	for k := range cur {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		n := cur[k]
		o, ok := old[k]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s 추가: %s (%s)", label, k, n))
		case !reflect.DeepEqual(o, n):
			out = append(out, fmt.Sprintf("%s 변경: %s (%s → %s)", label, k, o, n))
		}
	}
	return out
}

// printSecurityBlock writes the [보안 확인 필요] block when items is
// non-empty.
func printSecurityBlock(w io.Writer, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintln(w, SecurityHeader)
	for _, it := range items {
		fmt.Fprintf(w, "  - %s\n", it)
	}
}

// changeSummary describes a dry-run (6.2.2 step 9).
type changeSummary struct {
	OldCommit, NewCommit                            string
	ClustersAdded, ClustersRemoved, ClustersChanged []string
	K9s                                             manifestDiff
}

func summarize(old, cur *tree) changeSummary {
	s := changeSummary{NewCommit: cur.Commit}
	oldFiles := map[string]string{}
	var oldCat *catalog.ClusterCatalog
	if old != nil {
		s.OldCommit = old.Commit
		oldFiles = old.Files
		oldCat = old.Catalog
	}
	oldByName := map[string]catalog.Cluster{}
	if oldCat != nil {
		for _, c := range oldCat.Clusters {
			oldByName[c.Name] = c
		}
	}
	seen := map[string]bool{}
	if cur.Catalog != nil {
		for _, c := range cur.Catalog.Clusters {
			seen[c.Name] = true
			prev, ok := oldByName[c.Name]
			switch {
			case !ok:
				s.ClustersAdded = append(s.ClustersAdded, c.Name)
			case !sameJSON(prev, c):
				s.ClustersChanged = append(s.ClustersChanged, c.Name)
			}
		}
	}
	for name := range oldByName {
		if !seen[name] {
			s.ClustersRemoved = append(s.ClustersRemoved, name)
		}
	}
	sort.Strings(s.ClustersRemoved)
	s.K9s = compareManifests(filterPrefix(oldFiles, K9sDirName+"/"), filterPrefix(cur.Files, K9sDirName+"/"))
	return s
}

func (s changeSummary) print(w io.Writer) {
	oldC := "없음"
	if s.OldCommit != "" {
		oldC = short(s.OldCommit)
	}
	fmt.Fprintf(w, "변경 요약(dry-run): %s → %s\n", oldC, short(s.NewCommit))
	n := 0
	line := func(label string, items []string) {
		if len(items) == 0 {
			return
		}
		n++
		fmt.Fprintf(w, "  %s: %s\n", label, strings.Join(items, ", "))
	}
	line("클러스터 추가", s.ClustersAdded)
	line("클러스터 삭제", s.ClustersRemoved)
	line("클러스터 변경", s.ClustersChanged)
	line("k9s 파일 추가", s.K9s.Added)
	line("k9s 파일 삭제", s.K9s.Removed)
	line("k9s 파일 변경", s.K9s.Changed)
	if n == 0 {
		fmt.Fprintln(w, "  변경 없음")
	}
}

func filterPrefix(m map[string]string, prefix string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		if strings.HasPrefix(k, prefix) {
			out[k] = v
		}
	}
	return out
}

func sameJSON(a, b any) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ja) == string(jb)
}

// loadTree reads the previous tree at dir leniently (nil when absent).
func loadTree(dir string, commit string) *tree {
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	files, err := buildManifest(dir)
	if err != nil {
		files = map[string]string{}
	}
	t := &tree{Dir: dir, Files: files, Commit: commit}
	if data, err := os.ReadFile(filepath.Join(dir, CatalogFile)); err == nil {
		if cc, err := catalog.ParseCatalog(data); err == nil {
			t.Catalog = cc
		}
	}
	return t
}
