// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientauthv1 "k8s.io/client-go/pkg/apis/clientauthentication/v1"
)

// EnvExecInfo is set by client-go for exec credential plugins.
const EnvExecInfo = "KUBERNETES_EXEC_INFO"

// DefaultExecAPIVersion is used when KUBERNETES_EXEC_INFO is absent.
const DefaultExecAPIVersion = "client.authentication.k8s.io/v1"

// ExecInfo is the subset of KUBERNETES_EXEC_INFO dkctl uses.
type ExecInfo struct {
	APIVersion string
	// Interactive is nil when KUBERNETES_EXEC_INFO is absent.
	Interactive *bool
}

// ParseExecInfo parses KUBERNETES_EXEC_INFO. An empty value yields the
// defaults; malformed JSON is an error.
func ParseExecInfo(v string) (ExecInfo, error) {
	info := ExecInfo{APIVersion: DefaultExecAPIVersion}
	if strings.TrimSpace(v) == "" {
		return info, nil
	}
	var raw struct {
		APIVersion string `json:"apiVersion"`
		Spec       struct {
			Interactive *bool `json:"interactive"`
		} `json:"spec"`
	}
	if err := json.Unmarshal([]byte(v), &raw); err != nil {
		return info, fmt.Errorf("%s 파싱 실패: %w", EnvExecInfo, err)
	}
	if raw.APIVersion != "" {
		if !strings.HasPrefix(raw.APIVersion, "client.authentication.k8s.io/") {
			return info, fmt.Errorf("%s의 apiVersion을 지원하지 않습니다: %q", EnvExecInfo, raw.APIVersion)
		}
		info.APIVersion = raw.APIVersion
	}
	info.Interactive = raw.Spec.Interactive
	return info, nil
}

// WriteExecCredential writes exactly one ExecCredential JSON document
// (and a trailing newline) to w. The v1 Go types are used for every
// apiVersion: the status fields are identical in v1beta1.
func WriteExecCredential(w io.Writer, apiVersion, token string, exp time.Time) error {
	if apiVersion == "" {
		apiVersion = DefaultExecAPIVersion
	}
	t := metav1.NewTime(exp.UTC())
	cred := clientauthv1.ExecCredential{
		TypeMeta: metav1.TypeMeta{APIVersion: apiVersion, Kind: "ExecCredential"},
		Status: &clientauthv1.ExecCredentialStatus{
			Token:               token,
			ExpirationTimestamp: &t,
		},
	}
	b, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}
