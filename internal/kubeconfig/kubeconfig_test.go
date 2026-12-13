// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package kubeconfig

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/ideyedi/dkctl/internal/catalog"
)

func testCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "kubernetes"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

type fixture struct {
	cat  *catalog.ClusterCatalog
	exe  string
	home string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ca := testCA(t)
	mk := func(name, ns string, rw bool) catalog.Cluster {
		c := catalog.Cluster{
			Name: name, EKSName: name + "-eks", Region: "ap-northeast-2", AccountID: "123456789012",
			Endpoint:                 "https://" + strings.ToUpper(name) + ".gr7.ap-northeast-2.eks.amazonaws.com",
			CertificateAuthorityData: ca, DefaultNamespace: ns,
			Access: catalog.Access{RO: &catalog.ProfileRef{AWSProfile: name + "-ro"}},
		}
		if rw {
			c.Access.RW = &catalog.ProfileRef{AWSProfile: name + "-rw"}
		}
		return c
	}
	dir := t.TempDir()
	return fixture{
		cat:  &catalog.ClusterCatalog{APIVersion: catalog.APIVersion, Kind: catalog.KindClusterCatalog, Clusters: []catalog.Cluster{mk("alpha", "apps", true), mk("beta", "", false)}},
		exe:  filepath.Join(dir, "bin", "dkctl"),
		home: filepath.Join(dir, "my home", ".dkctl"),
	}
}

func profiles(cc *catalog.ClusterCatalog) map[string]catalog.ResolvedProfiles {
	out := map[string]catalog.ResolvedProfiles{}
	for _, c := range cc.Clusters {
		out[c.Name] = catalog.ResolvedProfiles{RO: c.Profile(catalog.RO), RW: c.Profile(catalog.RW)}
	}
	return out
}

func (f fixture) gen(t *testing.T, existing []byte, user map[string]bool) *Result {
	t.Helper()
	r, err := Generate(Input{Catalog: f.cat, Profiles: profiles(f.cat), Executable: f.exe, Home: f.home, Existing: existing, UserContexts: user})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	return r
}

func load(t *testing.T, data []byte) *clientcmdapi.Config {
	t.Helper()
	cfg, err := clientcmd.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestFreshGeneration(t *testing.T) {
	f := newFixture(t)
	r := f.gen(t, nil, nil)
	cfg := load(t, r.Data)

	if got := keys(cfg.Clusters); !reflect.DeepEqual(got, []string{"dkctl-alpha", "dkctl-beta"}) {
		t.Fatalf("clusters %v", got)
	}
	if got := keys(cfg.AuthInfos); !reflect.DeepEqual(got, []string{"dkctl-alpha-ro", "dkctl-alpha-rw", "dkctl-beta-ro"}) {
		t.Fatalf("users %v", got)
	}
	if got := keys(cfg.Contexts); !reflect.DeepEqual(got, []string{"alpha-ro", "alpha-rw", "beta-ro"}) {
		t.Fatalf("contexts %v", got)
	}
	if cfg.CurrentContext != "alpha-ro" {
		t.Fatalf("current %q", cfg.CurrentContext)
	}
	if len(r.Notices) != 1 {
		t.Fatalf("notices %v", r.Notices)
	}
	if ns := cfg.Contexts["alpha-ro"].Namespace; ns != "apps" {
		t.Fatalf("alpha ns %q", ns)
	}
	if ns := cfg.Contexts["beta-ro"].Namespace; ns != "default" {
		t.Fatalf("beta ns %q", ns)
	}
	if c := cfg.Clusters["dkctl-alpha"]; c.Server != "https://ALPHA.gr7.ap-northeast-2.eks.amazonaws.com" || !bytes.Contains(c.CertificateAuthorityData, []byte("BEGIN CERTIFICATE")) {
		t.Fatalf("cluster %+v", c)
	}
	e := cfg.AuthInfos["dkctl-alpha-rw"].Exec
	wantArgs := []string{"eks", "token", "--cluster-name", "alpha-eks", "--region", "ap-northeast-2", "--profile", "alpha-rw"}
	if e.APIVersion != ExecAPIVersion || e.Command != f.exe || !reflect.DeepEqual(e.Args, wantArgs) {
		t.Fatalf("exec %+v", e)
	}
	// Spec 6.1.3 args only, for ro users too (no hint-only extras).
	wantRO := []string{"eks", "token", "--cluster-name", "beta-eks", "--region", "ap-northeast-2", "--profile", "beta-ro"}
	if got := cfg.AuthInfos["dkctl-beta-ro"].Exec.Args; !reflect.DeepEqual(got, wantRO) {
		t.Fatalf("ro exec args %v", got)
	}
	if e.InteractiveMode != clientcmdapi.IfAvailableExecInteractiveMode || e.ProvideClusterInfo || e.InstallHint != InstallHint {
		t.Fatalf("exec flags %+v", e)
	}
	// DKCTL_HOME is always present with the absolute home path.
	if len(e.Env) != 1 || e.Env[0].Name != "DKCTL_HOME" || e.Env[0].Value != f.home || !filepath.IsAbs(e.Env[0].Value) {
		t.Fatalf("exec env %+v", e.Env)
	}
	// Deterministic output.
	if r2 := f.gen(t, nil, nil); !bytes.Equal(r.Data, r2.Data) {
		t.Fatal("output not deterministic")
	}
	// Serialized form uses certificate-authority-data and the exec env.
	s := string(r.Data)
	for _, want := range []string{"certificate-authority-data:", "name: DKCTL_HOME", "interactiveMode: IfAvailable", "apiVersion: client.authentication.k8s.io/v1"} {
		if !strings.Contains(s, want) {
			t.Errorf("serialized kubeconfig lacks %q", want)
		}
	}
}

func TestRegenerationPreservesUserEntriesNamespaceAndCurrent(t *testing.T) {
	f := newFixture(t)
	first := load(t, f.gen(t, nil, nil).Data)

	// User edits in the dkctl kubeconfig: namespace change, current-context
	// to rw, plus their own cluster/user/context.
	first.Contexts["alpha-ro"].Namespace = "team-a"
	first.CurrentContext = "alpha-rw"
	first.Clusters["kind-x"] = &clientcmdapi.Cluster{Server: "https://127.0.0.1:6443"}
	first.AuthInfos["kind-x"] = &clientcmdapi.AuthInfo{Token: "t"}
	first.Contexts["kind-x"] = &clientcmdapi.Context{Cluster: "kind-x", AuthInfo: "kind-x", Namespace: "ns"}
	// A stale dkctl entry with an outdated profile must be regenerated.
	first.AuthInfos["dkctl-alpha-ro"].Exec.Args[7] = "old-profile"
	edited, err := clientcmd.Write(*first)
	if err != nil {
		t.Fatal(err)
	}

	r := f.gen(t, edited, nil)
	cfg := load(t, r.Data)
	if cfg.CurrentContext != "alpha-rw" {
		t.Fatalf("rw current-context not preserved: %q", cfg.CurrentContext)
	}
	if len(r.Notices) != 0 {
		t.Fatalf("unexpected notices %v", r.Notices)
	}
	if ns := cfg.Contexts["alpha-ro"].Namespace; ns != "team-a" {
		t.Fatalf("namespace not preserved: %q", ns)
	}
	if cfg.Contexts["kind-x"] == nil || cfg.Clusters["kind-x"] == nil || cfg.AuthInfos["kind-x"] == nil {
		t.Fatal("user entries lost")
	}
	if p := cfg.AuthInfos["dkctl-alpha-ro"].Exec.Args[7]; p != "alpha-ro" {
		t.Fatalf("dkctl user not regenerated: %s", p)
	}
}

func TestCurrentContextUserFileKept(t *testing.T) {
	f := newFixture(t)
	first := load(t, f.gen(t, nil, nil).Data)
	first.CurrentContext = "my-user-ctx"
	b, _ := clientcmd.Write(*first)
	r := f.gen(t, b, map[string]bool{"my-user-ctx": true})
	if cfg := load(t, r.Data); cfg.CurrentContext != "my-user-ctx" {
		t.Fatalf("user-file current-context lost: %q", cfg.CurrentContext)
	}
	// Without the user context it is reset with a notice.
	r = f.gen(t, b, nil)
	if cfg := load(t, r.Data); cfg.CurrentContext != "alpha-ro" || len(r.Notices) != 1 ||
		r.Notices[0] != `현재 컨텍스트를 바꿨습니다: "my-user-ctx" -> alpha-ro. 이전 컨텍스트를 kubeconfig에서 찾을 수 없습니다.` {
		t.Fatalf("reset: %q %v", cfg.CurrentContext, r.Notices)
	}
}

func TestRemovedClusterIsDeletedAndCurrentReset(t *testing.T) {
	f := newFixture(t)
	first := load(t, f.gen(t, nil, nil).Data)
	first.CurrentContext = "beta-ro"
	b, _ := clientcmd.Write(*first)

	f.cat.Clusters = f.cat.Clusters[:1] // beta removed
	r := f.gen(t, b, nil)
	cfg := load(t, r.Data)
	if cfg.Contexts["beta-ro"] != nil || cfg.Clusters["dkctl-beta"] != nil || cfg.AuthInfos["dkctl-beta-ro"] != nil {
		t.Fatal("removed cluster entries remain")
	}
	if cfg.CurrentContext != "alpha-ro" || len(r.Notices) != 1 {
		t.Fatalf("current %q notices %v", cfg.CurrentContext, r.Notices)
	}
	// Standard <cluster>-ro/-rw contexts of a removed cluster are not
	// reported as deleted user contexts.
	if len(r.Warnings) != 0 {
		t.Fatalf("warnings %v", r.Warnings)
	}
}

func TestRWRemovedFromCatalog(t *testing.T) {
	f := newFixture(t)
	first := load(t, f.gen(t, nil, nil).Data)
	first.CurrentContext = "alpha-rw"
	b, _ := clientcmd.Write(*first)
	f.cat.Clusters[0].Access.RW = nil
	cfg := load(t, f.gen(t, b, nil).Data)
	if cfg.Contexts["alpha-rw"] != nil || cfg.AuthInfos["dkctl-alpha-rw"] != nil {
		t.Fatal("rw entries remain")
	}
	if cfg.CurrentContext != "alpha-ro" {
		t.Fatalf("current %q", cfg.CurrentContext)
	}
}

func TestNameCollisionDkctlWins(t *testing.T) {
	f := newFixture(t)
	existing := clientcmdapi.NewConfig()
	existing.Clusters["mine"] = &clientcmdapi.Cluster{Server: "https://x"}
	existing.AuthInfos["mine"] = &clientcmdapi.AuthInfo{}
	existing.Contexts["alpha-ro"] = &clientcmdapi.Context{Cluster: "mine", AuthInfo: "mine", Namespace: "theirs"}
	existing.CurrentContext = "alpha-ro"
	b, _ := clientcmd.Write(*existing)
	r := f.gen(t, b, nil)
	cfg := load(t, r.Data)
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "alpha-ro") {
		t.Fatalf("warnings %v", r.Warnings)
	}
	if c := cfg.Contexts["alpha-ro"]; c.AuthInfo != "dkctl-alpha-ro" || c.Namespace != "apps" {
		t.Fatalf("collision context %+v", c)
	}
	if cfg.Clusters["mine"] == nil {
		t.Fatal("user cluster lost")
	}
	if cfg.CurrentContext != "alpha-ro" {
		t.Fatal(cfg.CurrentContext)
	}
}

func TestEmptyExistingConfig(t *testing.T) {
	f := newFixture(t)
	empty := []byte("apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\npreferences: {}\ncurrent-context: \"\"\n")
	cfg := load(t, f.gen(t, empty, nil).Data)
	if cfg.CurrentContext != "alpha-ro" || len(cfg.Contexts) != 3 {
		t.Fatalf("%+v", cfg)
	}
}

func TestEmptyCatalog(t *testing.T) {
	f := newFixture(t)
	r, err := Generate(Input{Catalog: &catalog.ClusterCatalog{}, Executable: f.exe, Home: f.home})
	if err != nil {
		t.Fatal(err)
	}
	if load(t, r.Data).CurrentContext != "" {
		t.Fatal("current should be empty")
	}
}

func TestGenerateErrors(t *testing.T) {
	f := newFixture(t)
	if _, err := Generate(Input{Catalog: f.cat, Profiles: profiles(f.cat), Executable: "dkctl", Home: f.home}); err == nil {
		t.Fatal("relative executable accepted")
	}
	if _, err := Generate(Input{Catalog: f.cat, Profiles: profiles(f.cat), Executable: f.exe, Home: "rel"}); err == nil {
		t.Fatal("relative home accepted")
	}
	if _, err := Generate(Input{Catalog: f.cat, Profiles: map[string]catalog.ResolvedProfiles{}, Executable: f.exe, Home: f.home}); err == nil {
		t.Fatal("missing profiles accepted")
	}
	_, err := Generate(Input{Catalog: f.cat, Profiles: profiles(f.cat), Executable: f.exe, Home: f.home, Existing: []byte("{{{")})
	var pe *ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("bad existing: want *ParseError, got %v", err)
	}
	// The error tells how to recover: move the file aside, then apply.
	path := filepath.Join(f.home, "kubeconfig")
	if pe.Path != path || !strings.HasSuffix(err.Error(), RecoveryHint(path)) {
		t.Fatalf("recovery hint missing: %v", err)
	}
}

// TestRecoveryHint: the hint says what to do in words (no shell command,
// which would break on paths with spaces and on Windows) and quotes both
// paths.
func TestRecoveryHint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "my home", ".dkctl", "kubeconfig")
	h := RecoveryHint(path)
	q := func(p string) string {
		if runtime.GOOS == "windows" {
			return `"` + p + `"`
		}
		return strconv.Quote(p)
	}
	want := "이 파일을 다른 이름으로 옮긴 뒤 'dkctl config apply'를 실행해 다시 만드세요(직접 추가했던 항목은 옮겨 둔 파일에서 복사하세요). 옮길 파일: " +
		q(path) + ", 새 이름: " + q(path+".broken")
	if h != want {
		t.Fatalf("got  %s\nwant %s", h, want)
	}
	if strings.Contains(h, "mv ") {
		t.Fatalf("hint must not be a shell command: %s", h)
	}
	if got := quotePath(`C:\Users\First Last\.dkctl\kubeconfig`); runtime.GOOS == "windows" && got != `"C:\Users\First Last\.dkctl\kubeconfig"` {
		t.Fatalf("windows path quoted as %s", got)
	}
}

// TestDeletedCustomDkctlContextsWarned: contexts that use a dkctl user
// under a custom name are dkctl-owned and not recreated (6.1.3); apply says
// which ones it deleted, and that a deleted current-context was deleted
// rather than not found.
func TestDeletedCustomDkctlContextsWarned(t *testing.T) {
	f := newFixture(t)
	first := load(t, f.gen(t, nil, nil).Data)
	first.Contexts["alpha-monitoring"] = &clientcmdapi.Context{Cluster: "dkctl-alpha", AuthInfo: "dkctl-alpha-rw", Namespace: "monitoring"}
	first.Contexts["mine"] = &clientcmdapi.Context{Cluster: "kind-x", AuthInfo: "kind-x"}
	first.CurrentContext = "alpha-monitoring"
	b, err := clientcmd.Write(*first)
	if err != nil {
		t.Fatal(err)
	}
	r := f.gen(t, b, nil)
	cfg := load(t, r.Data)
	if _, ok := cfg.Contexts["alpha-monitoring"]; ok {
		t.Fatal("dkctl-owned custom context kept")
	}
	if _, ok := cfg.Contexts["mine"]; !ok {
		t.Fatal("user context dropped")
	}
	if len(r.Warnings) != 1 || r.Warnings[0] != `경고: dkctl 사용자를 쓰는 컨텍스트를 삭제했습니다: "alpha-monitoring"(사용자 dkctl-alpha-rw). `+
		`이 클러스터에 대해 dkctl이 다시 만드는 컨텍스트는 다음뿐입니다: alpha-ro, alpha-rw. namespace만 바꾸려면 'kubectl config set-context --current --namespace=…'를 쓰세요.` {
		t.Fatalf("warnings %v", r.Warnings)
	}
	if cfg.CurrentContext != "alpha-ro" || len(r.Notices) != 1 || r.Notices[0] != `현재 컨텍스트를 바꿨습니다: "alpha-monitoring" -> alpha-ro. 이전 컨텍스트가 삭제되었습니다.` {
		t.Fatalf("current %q notices %v", cfg.CurrentContext, r.Notices)
	}
	// Regenerating again warns no more.
	if r2 := f.gen(t, r.Data, nil); len(r2.Warnings) != 0 || len(r2.Notices) != 0 {
		t.Fatalf("second run: %v %v", r2.Warnings, r2.Notices)
	}
}

// TestDeletedDkctlContextsWording (#19): the warning names only what is
// really recreated. A ro-only cluster gets only <cluster>-ro, and a user
// whose cluster left the standard gets nothing recreated.
func TestDeletedDkctlContextsWording(t *testing.T) {
	f := newFixture(t)
	first := load(t, f.gen(t, nil, nil).Data)
	first.Contexts["beta-view"] = &clientcmdapi.Context{Cluster: "dkctl-beta", AuthInfo: "dkctl-beta-ro"}
	first.Contexts["gone-ctx"] = &clientcmdapi.Context{Cluster: "dkctl-gone", AuthInfo: "dkctl-gone-ro"}
	b, err := clientcmd.Write(*first)
	if err != nil {
		t.Fatal(err)
	}
	r := f.gen(t, b, nil)
	want := []string{
		`경고: dkctl 사용자를 쓰는 컨텍스트를 삭제했습니다: "beta-view"(사용자 dkctl-beta-ro). 이 클러스터에 대해 dkctl이 다시 만드는 컨텍스트는 다음뿐입니다: beta-ro. namespace만 바꾸려면 'kubectl config set-context --current --namespace=…'를 쓰세요.`,
		`경고: 표준에서 빠진 클러스터의 dkctl 사용자를 쓰던 컨텍스트를 삭제했습니다: "gone-ctx"(클러스터 gone, 사용자 dkctl-gone-ro).`,
	}
	if strings.Join(r.Warnings, "\n") != strings.Join(want, "\n") {
		t.Fatalf("warnings\n%s\nwant\n%s", strings.Join(r.Warnings, "\n"), strings.Join(want, "\n"))
	}
	for _, w := range r.Warnings {
		if strings.Contains(w, "gone-ro") && strings.Contains(w, "다시 만드") {
			t.Fatalf("nothing is recreated for a cluster outside the standard: %s", w)
		}
	}
}

func TestOwnershipHelpers(t *testing.T) {
	f := newFixture(t)
	cfg := load(t, f.gen(t, nil, nil).Data)
	cfg.Contexts["user"] = &clientcmdapi.Context{AuthInfo: "someone"}
	cases := []struct {
		name   string
		dk, rw bool
	}{
		{"alpha-ro", true, false}, {"alpha-rw", true, true}, {"beta-ro", true, false},
		{"user", false, false}, {"missing", false, false},
	}
	for _, c := range cases {
		if IsDkctlContext(cfg, c.name) != c.dk || IsDkctlRWContext(cfg, c.name) != c.rw {
			t.Errorf("%s: dk=%v rw=%v", c.name, IsDkctlContext(cfg, c.name), IsDkctlRWContext(cfg, c.name))
		}
	}
	if IsDkctlContext(nil, "x") {
		t.Fatal("nil cfg")
	}
	if got := ExecCommand(cfg); got != f.exe {
		t.Fatalf("exec command %q", got)
	}
}

func TestWriteAndReadExecCommand(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "kubeconfig")
	if got, err := ReadExecCommand(path); err != nil || got != "" {
		t.Fatalf("missing file: %q %v", got, err)
	}
	r := f.gen(t, nil, nil)
	if err := Write(path, r.Data); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".lock"); !os.IsNotExist(err) {
		t.Fatal("lock file left behind")
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(path)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("perm %v", st.Mode().Perm())
		}
	}
	got, err := ReadExecCommand(path)
	if err != nil || got != f.exe {
		t.Fatalf("exec command %q %v", got, err)
	}
	if rec, mismatch := CommandPathMismatch(path, f.exe); mismatch || rec != f.exe {
		t.Fatal("unexpected mismatch")
	}
	if rec, mismatch := CommandPathMismatch(path, "/other/dkctl"); !mismatch || rec != f.exe {
		t.Fatal("mismatch not detected")
	}
	// No Korean particle directly follows a variable path.
	if w := CommandPathWarning(f.exe, "/other/dkctl"); !strings.Contains(w, "(기록: "+f.exe+", 현재: /other/dkctl).") {
		t.Fatalf("warning %q", w)
	}
	if !strings.Contains(CommandPathWarning(f.exe, "/other/dkctl"), "dkctl config apply") {
		t.Fatal("warning text")
	}
}

func TestWriteWaitsForLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kubeconfig")
	old := LockTimeout
	t.Cleanup(func() { LockTimeout = old })
	LockTimeout = 300 * time.Millisecond

	if err := os.WriteFile(path+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := Write(path, []byte("x")); err == nil || !strings.Contains(err.Error(), ".lock") {
		t.Fatalf("expected lock error, got %v", err)
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Fatal("did not wait")
	}
	// The lock held by someone else must not be removed by us.
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatal("foreign lock removed")
	}
	// Released while waiting: succeeds.
	LockTimeout = 3 * time.Second
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = os.Remove(path + ".lock")
	}()
	if err := Write(path, []byte("y")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "y" {
		t.Fatalf("content %q", b)
	}
}

func TestLoadMergedAndActiveContext(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	dk := filepath.Join(dir, "dkctl-kubeconfig")
	first := load(t, f.gen(t, nil, nil).Data)
	first.CurrentContext = "alpha-rw"
	b, _ := clientcmd.Write(*first)
	if err := os.WriteFile(dk, b, 0o600); err != nil {
		t.Fatal(err)
	}
	user := filepath.Join(dir, "user-config")
	uc := clientcmdapi.NewConfig()
	uc.Clusters["u"] = &clientcmdapi.Cluster{Server: "https://u"}
	uc.AuthInfos["u"] = &clientcmdapi.AuthInfo{}
	uc.Contexts["u-ctx"] = &clientcmdapi.Context{Cluster: "u", AuthInfo: "u"}
	uc.CurrentContext = "u-ctx"
	ub, _ := clientcmd.Write(*uc)
	if err := os.WriteFile(user, ub, 0o600); err != nil {
		t.Fatal(err)
	}
	files := []string{dk, user, filepath.Join(dir, "missing")}

	names, err := ContextNames([]string{user})
	if err != nil || !names["u-ctx"] || len(names) != 1 {
		t.Fatalf("names %v %v", names, err)
	}
	a, err := ActiveContext(files, "")
	if err != nil {
		t.Fatal(err)
	}
	if a.Context != "alpha-rw" || !a.RW || !a.Dkctl || a.User != "dkctl-alpha-rw" {
		t.Fatalf("active %+v", a)
	}
	a, _ = ActiveContext(files, "u-ctx")
	if a.Dkctl || a.RW || a.User != "u" {
		t.Fatalf("override %+v", a)
	}
	a, _ = ActiveContext(files, "beta-ro")
	if !a.Dkctl || a.RW {
		t.Fatalf("beta %+v", a)
	}
	// User file first: its current-context wins in the merge.
	a, _ = ActiveContext([]string{user, dk}, "")
	if a.Context != "u-ctx" {
		t.Fatalf("merge order %+v", a)
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestCurrentContextNoticeWording: the current-context notices never put a
// Korean particle right after a context name, whose form (를/을, 로/으로,
// 가/이) would depend on the name. Covers the set, change and clear forms.
func TestCurrentContextNoticeWording(t *testing.T) {
	f := newFixture(t)
	first := load(t, f.gen(t, nil, nil).Data)
	first.CurrentContext = "beta-ro"
	b, _ := clientcmd.Write(*first)
	f.cat.Clusters = nil // every cluster removed: the current context is cleared
	r := f.gen(t, b, nil)
	if cfg := load(t, r.Data); cfg.CurrentContext != "" {
		t.Fatalf("current %q", cfg.CurrentContext)
	}
	want := `현재 컨텍스트를 비웠습니다: "beta-ro". 이전 컨텍스트를 kubeconfig에서 찾을 수 없습니다.`
	if len(r.Notices) != 1 || r.Notices[0] != want {
		t.Fatalf("notices %q, want %q", r.Notices, want)
	}
	particle := regexp.MustCompile(`(beta-ro|alpha-ro|"[^"]*")(을|를|이|가|로|으로|은|는|와|과)`)
	for _, n := range r.Notices {
		if particle.MatchString(n) {
			t.Fatalf("particle after a context name: %q", n)
		}
	}
}

// A held lock times out with the lock path at the end of the sentence.
func TestWriteLockTimeoutMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(lockName(path), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := LockTimeout
	LockTimeout = 0
	t.Cleanup(func() { LockTimeout = old })
	err := Write(path, []byte("x"))
	if err == nil || !strings.HasPrefix(err.Error(), "kubeconfig 잠금 파일을 얻지 못했습니다: "+lockName(path)+" (") {
		t.Fatalf("got %v", err)
	}
}
