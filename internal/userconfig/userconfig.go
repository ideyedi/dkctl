// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package userconfig loads and saves the user settings ~/.dkctl/config.yaml
// and resolves the AWS profiles a cluster uses.
package userconfig

import (
	"errors"
	"fmt"
	"os"

	"sigs.k8s.io/yaml"

	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
)

// Kind is the kind of config.yaml.
const Kind = "UserConfig"

// UserConfig is ~/.dkctl/config.yaml.
type UserConfig struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	// Standard pins the standard repository and ref (empty = build default).
	Standard StandardRef `json:"standard"`
	// Profiles maps cluster names to personal AWS profile names.
	Profiles map[string]ProfileOverride `json:"profiles,omitempty"`
}

// StandardRef selects the standard repository and ref.
type StandardRef struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"`
}

// ProfileOverride replaces the catalog AWS profiles of one cluster.
type ProfileOverride struct {
	RO string `json:"ro,omitempty"`
	RW string `json:"rw,omitempty"`
}

// New returns an empty user configuration.
func New() *UserConfig {
	return &UserConfig{APIVersion: catalog.APIVersion, Kind: Kind}
}

// Parse strictly parses config.yaml content.
func Parse(data []byte) (*UserConfig, error) {
	cfg := New()
	if err := yaml.UnmarshalStrict(data, cfg); err != nil {
		return nil, fmt.Errorf("config.yaml 파싱 실패: %w", err)
	}
	if cfg.APIVersion == "" {
		cfg.APIVersion = catalog.APIVersion
	}
	if cfg.Kind == "" {
		cfg.Kind = Kind
	}
	if cfg.APIVersion != catalog.APIVersion || cfg.Kind != Kind {
		return nil, fmt.Errorf("config.yaml: apiVersion/kind는 %s/%s여야 합니다(현재 %s/%s)",
			catalog.APIVersion, Kind, cfg.APIVersion, cfg.Kind)
	}
	return cfg, nil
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
	cfg, err := Parse(data)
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
