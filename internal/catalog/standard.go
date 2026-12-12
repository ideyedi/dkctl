// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package catalog

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

// KindStandard is the kind of dkctl.yaml.
const KindStandard = "Standard"

// SchemaVersion is the only standard schema version this dkctl understands.
const SchemaVersion = 1

// Standard is dkctl.yaml, the standard repository metadata.
type Standard struct {
	APIVersion      string      `json:"apiVersion"`
	Kind            string      `json:"kind"`
	SchemaVersion   int         `json:"schemaVersion"`
	MinDkctlVersion string      `json:"minDkctlVersion,omitempty"`
	K9s             StandardK9s `json:"k9s,omitempty"`
}

// StandardK9s holds the k9s-related standard settings.
type StandardK9s struct {
	// DefaultSkin is set in k9s config.yaml when it names no skin.
	DefaultSkin string `json:"defaultSkin,omitempty"`
	// RWSkin is applied to every rw context.
	RWSkin string `json:"rwSkin,omitempty"`
}

// ParseStandard strictly parses dkctl.yaml.
func ParseStandard(data []byte) (*Standard, error) {
	var s Standard
	if err := yaml.UnmarshalStrict(data, &s); err != nil {
		return nil, &ValidationError{File: "dkctl.yaml", Problems: []string{fmt.Sprintf("YAML 파싱 실패: %v", err)}}
	}
	return &s, nil
}

var skinNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// VersionCheck is the outcome of the minDkctlVersion comparison.
type VersionCheck struct {
	// Skipped is true when the running version cannot be compared
	// ("", "dev", core 0.0.0 or unparsable); Warning then explains it.
	Skipped bool
	Warning string
}

// Validate checks dkctl.yaml against the running dkctl version (spec 6.2.1).
// Skin file existence is checked by the caller (it needs the file tree);
// skin names are only checked to be plain file names here.
func (s *Standard) Validate(currentVersion string) (VersionCheck, error) {
	ve := &ValidationError{File: "dkctl.yaml"}
	var vc VersionCheck
	if s == nil {
		ve.add("내용이 비어 있습니다")
		return vc, ve
	}
	if s.APIVersion != APIVersion {
		ve.add("apiVersion은 %q여야 합니다(현재 %q)", APIVersion, s.APIVersion)
	}
	if s.Kind != KindStandard {
		ve.add("kind는 %q여야 합니다(현재 %q)", KindStandard, s.Kind)
	}
	if s.SchemaVersion != SchemaVersion {
		ve.add("schemaVersion %d는 지원하지 않습니다(지원: %d)", s.SchemaVersion, SchemaVersion)
	}
	for key, v := range map[string]string{"k9s.defaultSkin": s.K9s.DefaultSkin, "k9s.rwSkin": s.K9s.RWSkin} {
		if v != "" && !skinNameRE.MatchString(v) {
			ve.add("%s %q는 파일 이름 형식이어야 합니다", key, v)
		}
	}
	var err error
	vc, err = CheckMinVersion(s.MinDkctlVersion, currentVersion)
	if err != nil {
		ve.add("%v", err)
	}
	return vc, ve.orNil()
}

// SkinNames returns the non-empty skins referenced by dkctl.yaml.
func (s *Standard) SkinNames() []string {
	var out []string
	for _, n := range []string{s.K9s.DefaultSkin, s.K9s.RWSkin} {
		if n != "" {
			out = append(out, n)
		}
	}
	return out
}

// ParseCore parses the semver core MAJOR.MINOR.PATCH of v, ignoring a
// leading "v", any prerelease ("-...") and build metadata ("+...").
func ParseCore(v string) ([3]int, error) {
	var out [3]int
	s := strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return out, fmt.Errorf("버전 %q는 MAJOR.MINOR.PATCH 형식이 아닙니다", v)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || p == "" {
			return out, fmt.Errorf("버전 %q는 MAJOR.MINOR.PATCH 형식이 아닙니다", v)
		}
		out[i] = n
	}
	return out, nil
}

func compareCore(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		switch {
		case a[i] < b[i]:
			return -1
		case a[i] > b[i]:
			return 1
		}
	}
	return 0
}

// CheckMinVersion compares the running version with minDkctlVersion using
// semver cores only. An empty min imposes no constraint. A current version
// that is "", "dev", core 0.0.0 or unparsable skips the check with a warning.
func CheckMinVersion(minVersion, current string) (VersionCheck, error) {
	if strings.TrimSpace(minVersion) == "" {
		return VersionCheck{}, nil
	}
	minCore, err := ParseCore(minVersion)
	if err != nil {
		return VersionCheck{}, fmt.Errorf("minDkctlVersion: %w", err)
	}
	skip := func() (VersionCheck, error) {
		return VersionCheck{
			Skipped: true,
			Warning: fmt.Sprintf("경고: 개발 빌드(%q)라 표준 설정의 minDkctlVersion(%s) 검사를 건너뜁니다", current, minVersion),
		}, nil
	}
	if c := strings.TrimSpace(current); c == "" || c == "dev" {
		return skip()
	}
	cur, err := ParseCore(current)
	if err != nil || cur == [3]int{} {
		return skip()
	}
	if compareCore(cur, minCore) < 0 {
		return VersionCheck{}, fmt.Errorf("이 표준 설정은 dkctl %s 이상이 필요합니다(현재 %s)", minVersion, current)
	}
	return VersionCheck{}, nil
}
