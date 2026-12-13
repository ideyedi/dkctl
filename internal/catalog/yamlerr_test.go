// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package catalog

import (
	"strings"
	"testing"
)

// TestYAMLErrorText checks that parse errors of clusters.yaml and
// dkctl.yaml read as YAML errors: no "error converting YAML to JSON" or Go
// type wording, and lines as "N번째 줄".
func TestYAMLErrorText(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"syntax":    {"apiVersion: dkctl/v1\nclusters: [\n", "YAML 파싱 실패: 2번째 줄: YAML 문법 오류("},
		"type":      {"apiVersion: [a]\n", "YAML 파싱 실패: 1번째 줄: apiVersion: 문자열이어야 합니다(현재: 목록)"},
		"duplicate": {"apiVersion: dkctl/v1\napiVersion: dkctl/v1\n", `YAML 파싱 실패: 2번째 줄: 중복된 키: "apiVersion"`},
		"unknown":   {"apiVersion: dkctl/v1\nbogus: 1\n", `YAML 파싱 실패: 2번째 줄: 알 수 없는 키 "bogus"`},
	}
	for name, c := range cases {
		_, err := ParseCatalog([]byte(c.in))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %s", name, err, c.want)
			continue
		}
		for _, bad := range []string{"JSON", "json:", "Go struct", "Go value", "unmarshal"} {
			if strings.Contains(err.Error(), bad) {
				t.Errorf("%s: %v mentions %s", name, err, bad)
			}
		}
	}
	if _, err := ParseStandard([]byte("schemaVersion: one\n")); err == nil || !strings.Contains(err.Error(), `1번째 줄: schemaVersion: 정수여야 합니다(현재: 값 "one")`) {
		t.Errorf("dkctl.yaml: %v", err)
	}
}
