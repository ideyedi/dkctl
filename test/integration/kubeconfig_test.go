// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration

package integration

import (
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
)

// TestExecPluginKubeconfigEndToEnd covers the whole exec plugin path (spec
// M3): the M3 generator writes a kubeconfig whose user runs `dkctl eks
// token`, and the embedded kubectl uses it against a fake TLS API server that
// only accepts EKS bearer tokens.
func TestExecPluginKubeconfigEndToEnd(t *testing.T) {
	e, bin := eksSetup(t)

	var authorized atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer k8s-aws-v1.") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		authorized.Add(1)
		if r.URL.Path == "/version" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"major":"1","minor":"37","gitVersion":"v1.37.0-fake"}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	catYAML := fmt.Sprintf(`apiVersion: dkctl/v1
kind: ClusterCatalog
clusters:
  - name: it
    eksName: %s
    region: %s
    accountId: "111122223333"
    endpoint: %s
    certificateAuthorityData: %s
    access:
      ro:
        awsProfile: static
`, eksCluster, eksRegion, srv.URL, base64.StdEncoding.EncodeToString(caPEM))
	cat, err := catalog.ParseCatalog([]byte(catYAML))
	if err != nil {
		t.Fatal(err)
	}
	if err := cat.ValidateWith(catalog.ValidateOptions{ExtraHosts: []string{"127.0.0.1"}}); err != nil {
		t.Fatal(err)
	}
	res, err := kubeconfig.Generate(kubeconfig.Input{
		Catalog:    cat,
		Profiles:   map[string]catalog.ResolvedProfiles{"it": {RO: "static"}},
		Executable: bin,
		Home:       e.DkctlHome,
	})
	if err != nil {
		t.Fatal(err)
	}
	kc := filepath.Join(e.Root, "generated-kubeconfig")
	if err := kubeconfig.Write(kc, res.Data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Data), "dkctl-it-ro") {
		t.Fatalf("generated kubeconfig lacks the ro context:\n%s", res.Data)
	}
	// Spec 6.1.3: exactly these exec args, nothing older binaries reject.
	if args := res.Config.AuthInfos["dkctl-it-ro"].Exec.Args; strings.Join(args, " ") != "eks token --cluster-name "+eksCluster+" --region "+eksRegion+" --profile static" {
		t.Fatalf("exec args %v", args)
	}

	r := e.RunCmd(bin, []string{"--log-level", "debug", "kubectl", "--kubeconfig", kc, "get", "--raw", "/version"},
		"DKCTL_EXTRA_ENDPOINT_HOSTS=127.0.0.1")
	if r.Code != 0 {
		t.Fatalf("kubectl get --raw /version failed (exit %d):\n%s", r.Code, r.Combined())
	}
	if !strings.Contains(r.Stdout, "v1.37.0-fake") {
		t.Fatalf("unexpected stdout:\n%s", r.Stdout)
	}
	if authorized.Load() == 0 {
		t.Fatal("API server never saw an EKS bearer token")
	}
	// The secret key and the token body never appear in output.
	for _, s := range []string{eksStaticSecret, "k8s-aws-v1.aHR0c"} {
		if strings.Contains(r.Combined(), s) {
			t.Fatalf("output leaks %q", s)
		}
	}
	e.AssertUntouched()
}
