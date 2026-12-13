// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package catalog

import (
	"strconv"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// TestParseShapeErrorsNameLineAndEntry checks that type, unknown-key and
// duplicate-key errors of clusters.yaml and dkctl.yaml carry the line and
// the cluster entry (sigs.k8s.io/yaml decodes through JSON and loses both).
func TestParseShapeErrorsNameLineAndEntry(t *testing.T) {
	valid := validYAML(t)
	lineOf := func(s, sub string) int {
		i := strings.Index(s, sub)
		if i < 0 {
			t.Fatalf("%q not in fixture", sub)
		}
		return strings.Count(s[:i], "\n") + 1
	}
	cases := map[string]struct {
		old, new, at string // replace old by new; at locates the line
		want         string
	}{
		"region list": {
			old: "    region: cn-north-1\n", new: "    region: [cn-north-1]\n", at: "region: [cn-north-1]",
			want: "clusters[1](beta).region: 문자열이어야 합니다(현재: 목록)",
		},
		"unknown key": {
			old: "    region: ap-northeast-2\n", new: "    regoin: ap-northeast-2\n", at: "regoin",
			want: `clusters[0](alpha): 알 수 없는 키 "regoin" (비슷한 키: region)`,
		},
		"nested unknown": {
			old: "        awsProfile: beta-ro\n", new: "        profile: beta-ro\n", at: "profile: beta-ro",
			want: `clusters[1](beta).access.ro: 알 수 없는 키 "profile"`,
		},
		"label map": {
			old: "      env: dev\n", new: "      env: [dev]\n", at: "env: [dev]",
			want: "clusters[0](alpha).labels.env: 문자열이어야 합니다(현재: 목록)",
		},
		"access scalar": {
			old: "    access:\n      ro:\n        awsProfile: beta-ro\n", new: "    access: beta-ro\n", at: "access: beta-ro",
			want: "clusters[1](beta).access: 키: 값 형식의 맵이어야 합니다(현재: 값 \"beta-ro\")",
		},
		"credentialed url": {
			old: "    access:\n      ro:\n        awsProfile: beta-ro\n", new: "    access: https://u:SECRETCAT@h/x\n", at: "access: https://",
			want: "clusters[1](beta).access: 키: 값 형식의 맵이어야 합니다(현재: 값 \"https://***@h/x\")",
		},
		"duplicate in entry": {
			old: "    eksName: beta\n", new: "    eksName: beta\n    eksName: beta2\n", at: "eksName: beta2",
			want: `중복된 키: "clusters[1](beta).eksName" (처음 정의: `,
		},
		"clusters map": {
			old: "clusters:\n  - name: alpha", new: "clusters:\n  alpha:\n    name: alpha\n  x:\n  - name: alpha", at: "clusters:",
			want: "clusters: 목록이어야 합니다(현재: 맵)",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(valid, c.old) {
				t.Fatalf("%q not in fixture", c.old)
			}
			s := strings.Replace(valid, c.old, c.new, 1)
			_, err := ParseCatalog([]byte(s))
			if err == nil {
				t.Fatal("expected error")
			}
			want := "clusters.yaml: YAML 파싱 실패: " + strconv.Itoa(lineOf(s, c.at)) + "번째 줄: " + c.want
			if !strings.Contains(err.Error(), want) {
				t.Errorf("got %v\nwant %s", err, want)
			}
		})
	}

	_, err := ParseStandard([]byte("apiVersion: dkctl/v1\nkind: Standard\nschemaVersion: 1\nk9s:\n  rwSkn: red\n"))
	if err == nil || !strings.Contains(err.Error(), `dkctl.yaml: YAML 파싱 실패: 5번째 줄: k9s: 알 수 없는 키 "rwSkn" (비슷한 키: rwSkin)`) {
		t.Errorf("dkctl.yaml unknown key: %v", err)
	}
}

// TestParseShapeKeepsValidDocuments checks that the shape check accepts
// what the decoder accepts: scalars for string fields, null values, merge
// keys and aliases.
func TestParseShapeKeepsValidDocuments(t *testing.T) {
	s := strings.Replace(validYAML(t), "    defaultNamespace: apps\n", "    defaultNamespace:\n", 1)
	s = strings.Replace(s, "    labels:\n      env: dev\n", "    labels: &l\n      env: dev\n      num: 1\n", 1)
	s = strings.Replace(s, "    access:\n      ro:\n        awsProfile: beta-ro\n", "    labels: *l\n    access:\n      ro:\n        awsProfile: beta-ro\n", 1)
	cc, err := ParseCatalog([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if cc.Clusters[1].Labels["num"] != "1" {
		t.Errorf("labels: %v", cc.Clusters[1].Labels)
	}
	if _, err := ParseCatalog(nil); err != nil {
		t.Errorf("empty: %v", err)
	}
	if _, err := ParseStandard([]byte("base: &b\n  apiVersion: dkctl/v1\n")); err == nil || !strings.Contains(err.Error(), `1번째 줄: 알 수 없는 키 "base"`) {
		t.Errorf("unknown top key: %v", err)
	}
}

// TestParseAcceptsWhatUnmarshalStrictAccepts checks that acceptance is
// exactly that of yaml.UnmarshalStrict (spec 6.2.1): the shape check only
// explains a rejection, so case-insensitive keys and integral numbers
// without the !!int tag stay accepted.
func TestParseAcceptsWhatUnmarshalStrictAccepts(t *testing.T) {
	std := "apiVersion: dkctl/v1\nkind: Standard\n"
	stdDocs := map[string]bool{ // document → accepted
		std + "schemaVersion: 1\n":                       true,
		std + "schemaversion: 1\n":                       true,
		std + "SchemaVersion: 1\n":                       true,
		std + "schemaVersion: 1.0\n":                     true,
		std + "schemaVersion: 1e0\n":                     true,
		std + "schemaVersion: 0x1\n":                     true,
		std + "schemaVersion: 1\nk9s: {RwSkin: red}\n":   true,
		std + "schemaVersion: 1\nminDkctlVersion: 1.5\n": true,
		std + "schemaVersion: \"1\"\n":                   false,
		std + "schemaVersion: '1'\n":                     false,
		std + "schemaVersion: 1.5\n":                     false,
		std + "schemaVersion: true\n":                    false,
		std + "schemaVersion: .inf\n":                    false,
		std + "schemaVersion: 1\nschemaVersion: 1\n":     false,
		std + "schemaVersion: 1\nbogus: 1\n":             false,
	}
	for doc, ok := range stdDocs {
		var want Standard
		if strictOK := yaml.UnmarshalStrict([]byte(doc), &want) == nil; strictOK != ok {
			t.Fatalf("fixture %q: UnmarshalStrict accepts=%v, table says %v", doc, strictOK, ok)
		}
		got, err := ParseStandard([]byte(doc))
		if (err == nil) != ok {
			t.Errorf("ParseStandard(%q) err=%v, want accepted=%v", doc, err, ok)
			continue
		}
		if ok && got.SchemaVersion != want.SchemaVersion {
			t.Errorf("ParseStandard(%q) schemaVersion=%d, want %d", doc, got.SchemaVersion, want.SchemaVersion)
		}
	}

	valid := validYAML(t)
	ccDocs := map[string]struct {
		old, new string
		ok       bool
	}{
		"Region":          {"    region: ap-northeast-2\n", "    Region: ap-northeast-2\n", true},
		"Name":            {"  - name: alpha\n", "  - Name: alpha\n", true},
		"accountid":       {"    accountId: ", "    accountid: ", true},
		"Clusters":        {"clusters:\n", "Clusters:\n", true},
		"quoted label":    {"      env: dev\n", "      env: \"1\"\n", true},
		"number label":    {"      env: dev\n", "      env: 1\n", true},
		"list region":     {"    region: ap-northeast-2\n", "    region: [ap-northeast-2]\n", false},
		"duplicate exact": {"    region: ap-northeast-2\n", "    region: ap-northeast-2\n    region: ap-northeast-2\n", false},
	}
	for name, c := range ccDocs {
		if !strings.Contains(valid, c.old) {
			t.Fatalf("%s: %q not in fixture", name, c.old)
		}
		doc := strings.Replace(valid, c.old, c.new, 1)
		var want ClusterCatalog
		if strictOK := yaml.UnmarshalStrict([]byte(doc), &want) == nil; strictOK != c.ok {
			t.Fatalf("%s: UnmarshalStrict accepts=%v, table says %v", name, strictOK, c.ok)
		}
		got, err := ParseCatalog([]byte(doc))
		if (err == nil) != c.ok {
			t.Errorf("%s: ParseCatalog err=%v, want accepted=%v", name, err, c.ok)
			continue
		}
		if c.ok && (len(got.Clusters) != len(want.Clusters) || got.Clusters[0].Region != want.Clusters[0].Region) {
			t.Errorf("%s: ParseCatalog decoded %+v, want %+v", name, got.Clusters, want.Clusters)
		}
	}
}

// TestParseErrorOneHeader checks that a rejected document yields one
// "<file>: YAML 파싱 실패:" header followed by every problem, that values
// the decoder accepts are not blamed next to the real problem, and that
// the decoder message stands when the shape check finds nothing.
func TestParseErrorOneHeader(t *testing.T) {
	doc := "apiVersion: dkctl/v1\nKind: Standard\nschemaVersion: \"1\"\nbogus: 1\n"
	_, err := ParseStandard([]byte(doc))
	want := `dkctl.yaml: YAML 파싱 실패: 3번째 줄: schemaVersion: 정수여야 합니다(현재: 값 "1"); 4번째 줄: 알 수 없는 키 "bogus"`
	if err == nil || err.Error() != want {
		t.Errorf("got  %v\nwant %s", err, want)
	}

	_, err = ParseStandard([]byte("apiVersion: dkctl/v1\nschemaVersion: .inf\n"))
	if err == nil || !strings.HasPrefix(err.Error(), "dkctl.yaml: YAML 파싱 실패: ") || strings.Count(err.Error(), "YAML 파싱 실패") != 1 {
		t.Errorf("fallback: %v", err)
	}

	s := strings.Replace(validYAML(t), "    region: ap-northeast-2\n", "    Region: ap-northeast-2\n    regoin: x\n", 1)
	_, err = ParseCatalog([]byte(s))
	if err == nil || strings.Contains(err.Error(), `"Region"`) || !strings.Contains(err.Error(), `알 수 없는 키 "regoin"`) ||
		!strings.HasPrefix(err.Error(), "clusters.yaml: YAML 파싱 실패: ") || strings.Count(err.Error(), "YAML 파싱 실패") != 1 {
		t.Errorf("catalog: %v", err)
	}
}
