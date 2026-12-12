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
