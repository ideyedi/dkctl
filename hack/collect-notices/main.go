// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Command collect-notices gathers the NOTICE files of every module linked
// into dkctl and lists the reciprocal-licensed modules (spec 3.3, 11.6).
//
// go-licenses collects license files but is not documented to collect NOTICE
// files, so this tool does it separately. The package graph depends on
// GOOS/GOARCH, so hack/licenses.sh runs it once per target:
//
//	GOOS=linux GOARCH=amd64 go-licenses report ./cmd/dkctl > r.csv
//	GOOS=linux GOARCH=amd64 go run ./hack/collect-notices collect -report r.csv -o linux_amd64.json
//
// and then renders the union of all targets:
//
//	go run ./hack/collect-notices render -o THIRD_PARTY_LICENSES/NOTICES.txt *.json
//
// Reciprocal classification: the license name in the go-licenses report
// (third column, an SPDX identifier) is matched against the list of licenses
// that go-licenses v2 itself classifies as "reciprocal" (licenses/types.go).
// Forbidden/restricted licenses never get here: `go-licenses check` fails
// first.
package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// reciprocalLicenses mirrors go-licenses v2.0.1 licenses/types.go.
var reciprocalLicenses = map[string]bool{
	"APSL-1.0": true, "APSL-1.1": true, "APSL-1.2": true, "APSL-2.0": true,
	"CDDL-1.0": true, "CDDL-1.1": true, "CPL-1.0": true,
	"EPL-1.0": true, "EPL-2.0": true, "FreeImage": true, "IPL-1.0": true,
	"MPL-1.0": true, "MPL-1.1": true, "MPL-2.0": true, "Ruby": true,
}

// Module is one linked module (per target, then merged).
type Module struct {
	Path    string   `json:"path"`
	Version string   `json:"version"`
	Notices []Notice `json:"notices,omitempty"`
	// Licenses are the SPDX names go-licenses reported for this module.
	Licenses []string `json:"licenses,omitempty"`
	// Source is the upstream repository URL (from the license URL).
	Source string `json:"source,omitempty"`
	// Targets are the GOOS_GOARCH targets that link the module.
	Targets []string `json:"targets,omitempty"`
}

// Notice is one NOTICE file of a module.
type Notice struct {
	File string `json:"file"`
	Text string `json:"text"`
}

// Reciprocal reports whether any license of m is reciprocal.
func (m Module) Reciprocal() bool {
	for _, l := range m.Licenses {
		if reciprocalLicenses[l] {
			return true
		}
	}
	return false
}

// Report is the per-target output of `collect`.
type Report struct {
	Target  string             `json:"target"`
	Modules map[string]*Module `json:"modules"`
}

// goListPackage is the subset of `go list -json` used here.
type goListPackage struct {
	ImportPath string
	Standard   bool
	Module     *goListModule
}

type goListModule struct {
	Path    string
	Version string
	Dir     string
	Main    bool
	Replace *goListModule
}

// parseGoList decodes the concatenated JSON objects of `go list -deps -json`
// and returns the non-main modules keyed by path, with their source dirs.
func parseGoList(r io.Reader) (map[string]goListModule, error) {
	mods := map[string]goListModule{}
	dec := json.NewDecoder(r)
	for {
		var p goListPackage
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list output: %w", err)
		}
		if p.Standard || p.Module == nil || p.Module.Main {
			continue
		}
		m := *p.Module
		if m.Replace != nil {
			// Keep the original path; the code (and its NOTICE) comes from
			// the replacement.
			m.Dir = m.Replace.Dir
			if m.Replace.Version != "" {
				m.Version = m.Replace.Version
			}
		}
		mods[m.Path] = m
	}
	return mods, nil
}

// reportLine is one row of `go-licenses report` (library, license URL,
// license name).
type reportLine struct {
	Library, URL, License string
}

func parseReport(r io.Reader) ([]reportLine, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	var out []reportLine
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("go-licenses report: %w", err)
		}
		if len(rec) < 3 {
			continue
		}
		out = append(out, reportLine{Library: rec[0], URL: rec[1], License: rec[2]})
	}
	return out, nil
}

// moduleFor returns the longest module path that is lib or a prefix of lib.
func moduleFor(lib string, mods map[string]goListModule) string {
	best := ""
	for p := range mods {
		if (lib == p || strings.HasPrefix(lib, p+"/")) && len(p) > len(best) {
			best = p
		}
	}
	return best
}

var blobRE = regexp.MustCompile(`^(https://[^/]+/[^/]+/[^/]+)/(?:blob|tree|-/blob)/([^/]+)/`)

// sourceFromLicenseURL turns a license URL such as
// https://github.com/o/r/blob/v1.2.3/LICENSE into "https://github.com/o/r (v1.2.3)".
func sourceFromLicenseURL(u string) string {
	if m := blobRE.FindStringSubmatch(u); m != nil {
		return m[1] + " (" + m[2] + ")"
	}
	return ""
}

var noticeRE = regexp.MustCompile(`(?i)^notice(\.(txt|md|rst))?$`)

// readNotices returns the top-level NOTICE files of dir.
func readNotices(dir string) ([]Notice, error) {
	if dir == "" {
		return nil, nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Notice
	for _, e := range ents {
		if !e.Type().IsRegular() || !noticeRE.MatchString(e.Name()) {
			continue
		}
		bb, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, Notice{File: e.Name(), Text: strings.TrimRight(string(bb), "\n") + "\n"})
	}
	return out, nil
}

// collect builds the per-target report.
func collect(target string, mods map[string]goListModule, report []reportLine) (*Report, error) {
	rep := &Report{Target: target, Modules: map[string]*Module{}}
	for p, gm := range mods {
		notices, err := readNotices(gm.Dir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		rep.Modules[p] = &Module{Path: p, Version: gm.Version, Notices: notices, Targets: []string{target}}
	}
	for _, l := range report {
		p := moduleFor(l.Library, mods)
		if p == "" {
			continue
		}
		m := rep.Modules[p]
		if !contains(m.Licenses, l.License) {
			m.Licenses = append(m.Licenses, l.License)
			sort.Strings(m.Licenses)
		}
		if m.Source == "" {
			m.Source = sourceFromLicenseURL(l.URL)
		}
	}
	return rep, nil
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// merge unions per-target reports by module path.
func merge(reports []*Report) map[string]*Module {
	out := map[string]*Module{}
	for _, r := range reports {
		for p, m := range r.Modules {
			cur, ok := out[p]
			if !ok {
				c := *m
				c.Notices = append([]Notice(nil), m.Notices...)
				c.Licenses = append([]string(nil), m.Licenses...)
				c.Targets = append([]string(nil), m.Targets...)
				out[p] = &c
				continue
			}
			for _, l := range m.Licenses {
				if !contains(cur.Licenses, l) {
					cur.Licenses = append(cur.Licenses, l)
				}
			}
			sort.Strings(cur.Licenses)
			for _, t := range m.Targets {
				if !contains(cur.Targets, t) {
					cur.Targets = append(cur.Targets, t)
				}
			}
			sort.Strings(cur.Targets)
			if cur.Source == "" {
				cur.Source = m.Source
			}
			if len(cur.Notices) == 0 {
				cur.Notices = m.Notices
			}
		}
	}
	return out
}

// render writes NOTICES.txt: the NOTICE files per module, then the
// reciprocal-licensed module section.
func render(w io.Writer, mods map[string]*Module, allTargets int) error {
	paths := make([]string, 0, len(mods))
	for p := range mods {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var b bytes.Buffer
	b.WriteString("Third-party NOTICE files for dkctl\n")
	b.WriteString("==================================\n\n")
	b.WriteString("NOTICE files found at the top level of the Go modules linked into dkctl\n")
	b.WriteString("(union over linux/darwin/windows x amd64/arm64). License texts are in the\n")
	b.WriteString("per-module directories next to this file.\n\n")
	n := 0
	for _, p := range paths {
		m := mods[p]
		for _, nt := range m.Notices {
			n++
			fmt.Fprintf(&b, "----------------------------------------------------------------------\n")
			fmt.Fprintf(&b, "%s %s (%s)\n", m.Path, m.Version, nt.File)
			fmt.Fprintf(&b, "----------------------------------------------------------------------\n\n")
			b.WriteString(nt.Text)
			b.WriteString("\n")
		}
	}
	if n == 0 {
		b.WriteString("(no NOTICE files found)\n\n")
	}
	b.WriteString("======================================================================\n")
	b.WriteString("Reciprocal-licensed modules\n")
	b.WriteString("======================================================================\n\n")
	b.WriteString("These modules are used unmodified. Their source code is available at the\n")
	b.WriteString("listed locations.\n\n")
	r := 0
	for _, p := range paths {
		m := mods[p]
		if !m.Reciprocal() {
			continue
		}
		r++
		src := m.Source
		if src == "" {
			src = "https://pkg.go.dev/" + m.Path + "@" + m.Version
		}
		fmt.Fprintf(&b, "- %s %s\n  License: %s\n  Source:  %s\n", m.Path, m.Version, strings.Join(m.Licenses, ", "), src)
		if allTargets > 0 && len(m.Targets) < allTargets {
			fmt.Fprintf(&b, "  Targets: %s\n", strings.Join(m.Targets, ", "))
		}
	}
	if r == 0 {
		b.WriteString("(none)\n")
	}
	_, err := w.Write(b.Bytes())
	return err
}

func runCollect(args []string) error {
	fs := flag.NewFlagSet("collect", flag.ContinueOnError)
	reportPath := fs.String("report", "", "go-licenses report CSV for the same GOOS/GOARCH")
	out := fs.String("o", "", "output JSON file")
	pkg := fs.String("pkg", "./cmd/dkctl", "main package")
	goList := fs.String("go-list", "", "read `go list -deps -json` output from this file instead of running go")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return errors.New("collect: -o is required")
	}
	var listOut []byte
	var err error
	if *goList != "" {
		listOut, err = os.ReadFile(*goList)
	} else {
		cmd := exec.Command("go", "list", "-deps", "-json", *pkg)
		cmd.Stderr = os.Stderr
		listOut, err = cmd.Output()
	}
	if err != nil {
		return fmt.Errorf("go list: %w", err)
	}
	mods, err := parseGoList(bytes.NewReader(listOut))
	if err != nil {
		return err
	}
	var report []reportLine
	if *reportPath != "" {
		f, err := os.Open(*reportPath)
		if err != nil {
			return err
		}
		defer f.Close()
		if report, err = parseReport(f); err != nil {
			return err
		}
	}
	target := goEnv("GOOS") + "_" + goEnv("GOARCH")
	rep, err := collect(target, mods, report)
	if err != nil {
		return err
	}
	bb, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(*out, bb, 0o644)
}

func goEnv(key string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	out, err := exec.Command("go", "env", key).Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func runRender(args []string) error {
	fs := flag.NewFlagSet("render", flag.ContinueOnError)
	out := fs.String("o", "", "output NOTICES.txt")
	reciprocalOut := fs.String("reciprocal-out", "", "also write the reciprocal module paths, one per line")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" || fs.NArg() == 0 {
		return errors.New("render: -o and at least one collect JSON file are required")
	}
	var reports []*Report
	for _, f := range fs.Args() {
		bb, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var r Report
		if err := json.Unmarshal(bb, &r); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		reports = append(reports, &r)
	}
	mods := merge(reports)
	var b bytes.Buffer
	if err := render(&b, mods, len(reports)); err != nil {
		return err
	}
	if err := os.WriteFile(*out, b.Bytes(), 0o644); err != nil {
		return err
	}
	if *reciprocalOut != "" {
		var lines []string
		for p, m := range mods {
			if m.Reciprocal() {
				lines = append(lines, p+" "+m.Version+" "+strings.Join(m.Licenses, ","))
			}
		}
		sort.Strings(lines)
		txt := strings.Join(lines, "\n")
		if txt != "" {
			txt += "\n"
		}
		return os.WriteFile(*reciprocalOut, []byte(txt), 0o644)
	}
	return nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: collect-notices collect|render [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "collect":
		err = runCollect(os.Args[2:])
	case "render":
		err = runRender(os.Args[2:])
	default:
		err = fmt.Errorf("unknown subcommand %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "collect-notices:", err)
		os.Exit(1)
	}
}
