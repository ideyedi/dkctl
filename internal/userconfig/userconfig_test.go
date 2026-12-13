// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package userconfig

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/internal/catalog"
)

func TestLoadMissingIsEmpty(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Standard.Repo != "" || cfg.Standard.Ref != "" || len(cfg.Profiles) != 0 {
		t.Fatalf("not empty: %+v", cfg)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.yaml")
	cfg := New()
	cfg.Standard = StandardRef{Repo: "file:///tmp/repo", Ref: "v1"}
	cfg.Profiles = map[string]ProfileOverride{"alpha": {RO: "my-ro", RW: "my-rw"}}
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("perm %v", st.Mode().Perm())
		}
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Standard != cfg.Standard || got.Profiles["alpha"].RW != "my-rw" {
		t.Fatalf("round trip: %+v", got)
	}
	// unpin: empty values are kept as empty strings
	got.Standard = StandardRef{}
	if err := Save(p, got); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "repo: \"\"") {
		t.Fatalf("saved: %s", b)
	}
}

func TestStrictParse(t *testing.T) {
	if _, err := Parse([]byte("apiVersion: dkctl/v1\nkind: UserConfig\nbogus: 1\n")); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := Parse([]byte("apiVersion: dkctl/v2\nkind: UserConfig\n")); err == nil {
		t.Fatal("bad apiVersion accepted")
	}
	cfg, err := Parse([]byte("standard:\n  ref: main\n"))
	if err != nil || cfg.Standard.Ref != "main" || cfg.Kind != Kind {
		t.Fatalf("%+v %v", cfg, err)
	}
}

func cluster(name, ro, rw string) catalog.Cluster {
	c := catalog.Cluster{Name: name, Access: catalog.Access{RO: &catalog.ProfileRef{AWSProfile: ro}}}
	if rw != "" {
		c.Access.RW = &catalog.ProfileRef{AWSProfile: rw}
	}
	return c
}

func TestResolveProfile(t *testing.T) {
	a := cluster("alpha", "cat-ro", "cat-rw")
	b := cluster("beta", "beta-ro", "")
	cfg := New()
	if p, _ := cfg.ResolveProfile(a, catalog.RO); p != "cat-ro" {
		t.Fatal(p)
	}
	cfg.Profiles = map[string]ProfileOverride{"alpha": {RW: "my-rw"}, "beta": {RW: "x"}}
	if p, _ := cfg.ResolveProfile(a, catalog.RO); p != "cat-ro" {
		t.Fatalf("ro falls back to catalog: %s", p)
	}
	if p, _ := cfg.ResolveProfile(a, catalog.RW); p != "my-rw" {
		t.Fatalf("rw override: %s", p)
	}
	if _, err := cfg.ResolveProfile(b, catalog.RW); !errors.Is(err, ErrNoRW) {
		t.Fatalf("beta rw: %v", err)
	}
	var nilCfg *UserConfig
	if p, _ := nilCfg.ResolveProfile(a, catalog.RW); p != "cat-rw" {
		t.Fatal(p)
	}
}

func TestResolveSameProfileWarning(t *testing.T) {
	cc := &catalog.ClusterCatalog{Clusters: []catalog.Cluster{cluster("alpha", "a-ro", "a-rw"), cluster("beta", "b-ro", "")}}
	cfg := New()
	cfg.Profiles = map[string]ProfileOverride{"alpha": {RO: "same", RW: "same"}}
	got, warns, err := cfg.Resolve(cc)
	if err != nil {
		t.Fatal(err)
	}
	if got["alpha"] != (catalog.ResolvedProfiles{RO: "same", RW: "same"}) || got["beta"] != (catalog.ResolvedProfiles{RO: "b-ro"}) {
		t.Fatalf("%+v", got)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "alpha") {
		t.Fatalf("warnings %v", warns)
	}
	if _, same := SameProfileWarning("beta", got["beta"]); same {
		t.Fatal("no rw must not warn")
	}
}

func TestParseUnknownKeyIsYAMLError(t *testing.T) {
	_, err := Parse([]byte("apiVersion: dkctl/v1\nkind: UserConfig\nprofile:\n  alpha: {}\n"))
	if err == nil || err.Error() != `config.yaml: 3번째 줄: 알 수 없는 키 "profile"` {
		t.Fatalf("got %v", err)
	}
	_, err = Parse([]byte("profiles:\n  alpha:\n    r0: x\n"))
	if err == nil || err.Error() != `config.yaml: 3번째 줄: 알 수 없는 키 "profiles.alpha.r0"` {
		t.Fatalf("nested: %v", err)
	}
	_, err = Parse([]byte("standard: [1]\n"))
	if err == nil || strings.Contains(err.Error(), "JSON") || strings.Contains(err.Error(), "json:") {
		t.Fatalf("type error mentions JSON: %v", err)
	}
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("profles: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || err.Error() != p+`: 1번째 줄: 알 수 없는 키 "profles"` {
		t.Fatalf("load: %v", err)
	}
}

func TestSetStandardSource(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]struct {
		in, repo, ref, want string
	}{
		"keeps comments and order": {
			in:   "# mine\nprofiles: # personal\n  alpha:\n    ro: my-ro\nstandard:\n  repo: \"\" # pin\n  ref: \"\"\n",
			repo: "file:///r.git", ref: "v1",
			want: "# mine\nprofiles: # personal\n  alpha:\n    ro: my-ro\nstandard:\n  repo: file:///r.git # pin\n  ref: v1\n",
		},
		"unpin": {
			in:   "standard:\n  repo: file:///r.git\n  ref: v1\n",
			want: "standard:\n  repo: \"\"\n  ref: \"\"\n",
		},
		"adds standard": {
			in:   "kind: UserConfig # k\n",
			repo: "/b", ref: "1.0",
			want: "kind: UserConfig # k\nstandard:\n  repo: /b\n  ref: \"1.0\"\n",
		},
		"null standard": {
			in:   "standard:\n",
			repo: "/b", ref: "true",
			want: "standard:\n  repo: /b\n  ref: \"true\"\n",
		},
	}
	for name, c := range cases {
		p := filepath.Join(dir, name+".yaml")
		if err := os.WriteFile(p, []byte(c.in), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := SetStandardSource(p, c.repo, c.ref); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, _ := os.ReadFile(p)
		if string(got) != c.want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, c.want)
		}
		cfg, err := Load(p)
		if err != nil || cfg.Standard.Repo != c.repo || cfg.Standard.Ref != c.ref {
			t.Errorf("%s: reload %+v %v", name, cfg, err)
		}
	}
	missing := filepath.Join(dir, "new", "config.yaml")
	if err := SetStandardSource(missing, "/r", "main"); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(missing); err != nil || cfg.Standard.Repo != "/r" || cfg.Kind != Kind {
		t.Fatalf("missing: %+v %v", cfg, err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(missing); st.Mode().Perm() != 0o600 {
			t.Errorf("perm %v", st.Mode().Perm())
		}
	}
}

func TestUnknownProfileClusters(t *testing.T) {
	cc := &catalog.ClusterCatalog{Clusters: []catalog.Cluster{cluster("alpha", "a-ro", "a-rw"), cluster("beta", "b-ro", "")}}
	cfg := New()
	cfg.Profiles = map[string]ProfileOverride{"alpah": {RO: "x"}, "alpha": {RW: "y"}, "beta": {RO: "z", RW: "w"}}
	got := cfg.UnknownProfileClusters(cc)
	want := []string{
		`config.yaml profiles에 있는 클러스터가 카탈로그에 없습니다: "alpah" (사용 가능: alpha, beta)`,
		`config.yaml profiles.beta.rw는 쓰이지 않습니다. 카탈로그에 클러스터 "beta"의 rw 권한이 정의되어 있지 않습니다`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %q", got)
	}
	if New().UnknownProfileClusters(cc) != nil {
		t.Error("no profiles must give nothing")
	}
}

// TestParseErrorsAreYAML checks that syntax errors, values of the wrong
// kind and duplicate keys name their line in Korean, without the JSON and
// Go wording of a YAML→JSON decoder.
func TestParseErrorsAreYAML(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"syntax":         {"apiVersion: dkctl/v1\nstandard:\n  ref: [\n", "config.yaml: 3번째 줄: YAML 문법 오류(did not find expected node content)"},
		"list as ref":    {"standard:\n  ref: [a, b]\n", "config.yaml: 2번째 줄: standard.ref: 문자열이어야 합니다(현재: 목록)"},
		"scalar map":     {"profiles:\n  alpha: x\n", `config.yaml: 2번째 줄: profiles.alpha: 키: 값 형식의 맵이어야 합니다(현재: 값 "x")`},
		"list root":      {"- a\n", "config.yaml: 1번째 줄: 최상위는 키: 값 형식의 맵이어야 합니다"},
		"duplicate":      {"profiles:\n  alpha:\n    ro: a\n  alpha:\n    ro: b\n", `config.yaml: 4번째 줄: 중복된 키: "profiles.alpha" (처음 정의: 2번째 줄)`},
		"duplicate leaf": {"standard:\n  ref: a\n  ref: b\n", `config.yaml: 3번째 줄: 중복된 키: "standard.ref" (처음 정의: 2번째 줄)`},
		"tab":            {"\tbad: 1\n", "config.yaml: YAML 문법 오류(found character that cannot start any token)"},
		// The value is quoted with its credentials redacted (spec 12.4).
		"credentialed url": {"standard: \"https://user:SECRETCFG@host/x?token=SECRETQ\"\n", `config.yaml: 1번째 줄: standard: 키: 값 형식의 맵이어야 합니다(현재: 값 "https://***@host/x")`},
	}
	for name, c := range cases {
		_, err := Parse([]byte(c.in))
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: got %v, want %s", name, err, c.want)
			continue
		}
		for _, bad := range []string{"JSON", "json", "Go struct", "unmarshal"} {
			if strings.Contains(err.Error(), bad) {
				t.Errorf("%s: %v mentions %s", name, err, bad)
			}
		}
	}
	// Scalars that are not YAML strings are refs as written.
	cfg, err := Parse([]byte("standard:\n  ref: 1.10\nprofiles:\n  alpha:\n    ro: true\n"))
	if err != nil || cfg.Standard.Ref != "1.10" || cfg.Profiles["alpha"].RO != "true" {
		t.Errorf("scalars: %+v %v", cfg, err)
	}
	// Aliases resolve to their anchor.
	cfg, err = Parse([]byte("standard:\n  ref: &r main\nprofiles:\n  alpha:\n    ro: *r\n"))
	if err != nil || cfg.Profiles["alpha"].RO != "main" {
		t.Errorf("alias: %+v %v", cfg, err)
	}
}

// TestSetStandardSourceKeepsAliases checks that a pinned value which is an
// anchor is replaced, not edited: the aliases keep the old value.
func TestSetStandardSourceKeepsAliases(t *testing.T) {
	cases := map[string]struct {
		in   string
		want map[string]string // profile ro values after the edit
	}{
		"anchored ref": {
			in:   "apiVersion: dkctl/v1\nkind: UserConfig\nstandard:\n  ref: &r main\nprofiles:\n  alpha:\n    ro: *r\n  beta:\n    ro: *r\n",
			want: map[string]string{"alpha": "main", "beta": "main"},
		},
		"aliased ref": {
			in:   "apiVersion: dkctl/v1\nkind: UserConfig\nprofiles:\n  alpha:\n    ro: &p main\nstandard:\n  ref: *p\n",
			want: map[string]string{"alpha": "main"},
		},
		"anchored repo": {
			in:   "standard:\n  repo: &u old\n  ref: x\nprofiles:\n  alpha:\n    ro: *u\n",
			want: map[string]string{"alpha": "old"},
		},
	}
	for name, c := range cases {
		p := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(p, []byte(c.in), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := SetStandardSource(p, "file:///r", "stable"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		cfg, err := Load(p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if cfg.Standard.Repo != "file:///r" || cfg.Standard.Ref != "stable" {
			t.Errorf("%s: standard %+v", name, cfg.Standard)
		}
		if b, _ := os.ReadFile(p); name == "anchored repo" && strings.Contains(string(b), "&u") {
			t.Errorf("%s: anchor without aliases kept:\n%s", name, b)
		}
		for prof, ro := range c.want {
			if cfg.Profiles[prof].RO != ro {
				b, _ := os.ReadFile(p)
				t.Errorf("%s: profiles.%s.ro = %q, want %q\n%s", name, prof, cfg.Profiles[prof].RO, ro, b)
			}
		}
	}
}
