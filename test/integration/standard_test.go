// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build integration && dkctltest

// Integration tests of the standard configuration distribution (spec 6.2,
// M4). They drive internal/standard directly against a local bare
// repository served as file://. Run with:
//
//	go test -tags 'integration dkctltest' ./test/integration/ -run 'Sync|Apply|Recover|Standard'
//
// They need the dkctltest tag: the fixture commits are unsigned, so stdEnv
// switches signature verification off with DKCTL_TEST_ALLOWED_SIGNERS
// pointing at an empty file, which keeps them working once the owner
// fills the embedded trust/allowed_signers. standard_dkctltest_test.go
// turns verification on with a test key and injects apply failures.
package integration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/ideyedi/dkctl/internal/buildinfo"
	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/standard"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

func TestSyncStandardKubeconfigAndK9s(t *testing.T) {
	e, p := stdEnv(t)
	r := newStdRepo(t, "")
	head := runGitT(t, r.work, "rev-parse", "HEAD")
	out, _ := mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})
	if want := "표준 설정 동기화 완료: stable @ " + head[:12] + " (클러스터 2개)\n"; out != want {
		t.Errorf("stdout %q, want %q", out, want)
	}

	cfg, err := clientcmd.LoadFromFile(p.Kubeconfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"alpha-ro", "alpha-rw", "beta-ro"} {
		ctx := cfg.Contexts[c]
		if ctx == nil {
			t.Fatalf("missing context %s", c)
		}
		if !strings.HasPrefix(ctx.Cluster, "dkctl-") || !strings.HasPrefix(ctx.AuthInfo, "dkctl-") {
			t.Errorf("%s: cluster %q user %q lack dkctl- prefix", c, ctx.Cluster, ctx.AuthInfo)
		}
	}
	if cfg.Contexts["beta-rw"] != nil {
		t.Error("beta-rw must not exist (no rw access)")
	}
	u := cfg.AuthInfos["dkctl-alpha-rw"]
	if u == nil || u.Exec == nil {
		t.Fatal("dkctl-alpha-rw exec user missing")
	}
	wantArgs := "eks token --cluster-name alpha-eks --region us-east-1 --profile dkctl-alpha-rw"
	// Hint-only flags (--dkctl-cluster, ...) may follow the token flags.
	if !strings.HasPrefix(strings.Join(u.Exec.Args, " ")+" ", wantArgs+" ") {
		t.Errorf("exec args %q", u.Exec.Args)
	}
	if len(u.Exec.Env) == 0 || u.Exec.Env[0].Name != "DKCTL_HOME" || u.Exec.Env[0].Value != e.DkctlHome {
		t.Errorf("exec env %+v", u.Exec.Env)
	}
	if cfg.CurrentContext != "alpha-ro" {
		t.Errorf("current-context %q", cfg.CurrentContext)
	}

	st, err := standard.LoadState(p)
	if err != nil || st.Commit != head || st.Ref != "stable" || st.Repo != r.URL || st.AppliedAt.IsZero() || len(st.Files) == 0 {
		t.Fatalf("state %+v %v", st, err)
	}
	if _, ok := st.Files["clusters.yaml"]; !ok {
		t.Error("manifest lacks clusters.yaml")
	}
	if _, err := os.Stat(filepath.Join(p.StandardCurrent(), ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Error("current/ must not contain .git")
	}
	noLeftovers(t, p)

	// Real k9s renderer output.
	conf := snapshotFile(filepath.Join(p.K9sDir(), "config.yaml"))
	if !strings.Contains(conf, "skipLatestRevCheck: true") {
		t.Errorf("forced keys missing in k9s config.yaml:\n%s", conf)
	}
	if _, err := os.Stat(filepath.Join(p.K9sDir(), "plugins.yaml")); err != nil {
		t.Errorf("plugins.yaml: %v", err)
	}
	plugins := snapshotFile(filepath.Join(p.K9sDir(), "plugins.yaml"))
	if strings.Contains(plugins, "x-dkctl-os") || !strings.Contains(plugins, "pod-describe") {
		t.Errorf("plugins.yaml not filtered/merged:\n%s", plugins)
	}
	if _, err := os.Stat(filepath.Join(p.K9sDir(), "clusters", "dkctl-alpha", "alpha-ro", "hotkeys.yaml")); err != nil {
		t.Errorf("per-context hotkeys: %v", err)
	}
	if rw := snapshotFile(filepath.Join(p.K9sDir(), "clusters", "dkctl-alpha", "alpha-rw", "config.yaml")); !strings.Contains(rw, "dkctl-rw") {
		t.Errorf("rw context config.yaml lacks rw skin:\n%s", rw)
	}

	// config.yaml records the explicit --repo/--ref.
	uc, err := userconfig.LoadFrom(p)
	if err != nil || uc.Standard.Repo != r.URL || uc.Standard.Ref != "stable" {
		t.Fatalf("config.yaml standard: %+v %v", uc.Standard, err)
	}

	// Status.
	s, err := standard.StatusInfo(t.Context(), p, true)
	if err != nil || !s.Synced || s.Clusters != 2 || s.Commit != head || s.Remote != standard.RemoteLatest || !s.Pinned {
		t.Fatalf("status %+v %v", s, err)
	}
	r.commit("next", nil)
	if s, _ := standard.StatusInfo(t.Context(), p, true); s.Remote != standard.RemoteBehind {
		t.Errorf("remote state after new commit: %q", s.Remote)
	}
}

func TestSyncPinShaAndUnpin(t *testing.T) {
	_, p := stdEnv(t)
	r := newStdRepo(t, "")
	prevURL, prevRef := buildinfo.ConfigRepoURL, buildinfo.DefaultConfigRef
	buildinfo.ConfigRepoURL, buildinfo.DefaultConfigRef = r.URL, "stable"
	t.Cleanup(func() { buildinfo.ConfigRepoURL, buildinfo.DefaultConfigRef = prevURL, prevRef })

	pinned := runGitT(t, r.work, "rev-parse", "HEAD")
	mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: pinned})
	newer := r.commit("newer", func(dir string) {
		editFile(t, filepath.Join(dir, "k9s", "aliases.yaml"), "sec: v1/secrets", "sec: v1/secrets\n  no: v1/nodes")
	})

	// A plain sync keeps the pin (repo and ref come from config.yaml).
	mustSync(t, p, standard.SyncOptions{})
	st, _ := standard.LoadState(p)
	if st.Commit != pinned {
		t.Fatalf("pinned sync moved to %s", st.Commit)
	}
	uc, _ := userconfig.LoadFrom(p)
	if uc.Standard.Repo != r.URL || uc.Standard.Ref != pinned {
		t.Fatalf("pin not persisted: %+v", uc.Standard)
	}

	// --unpin returns to the build defaults and clears config.yaml.
	mustSync(t, p, standard.SyncOptions{Unpin: true})
	st, _ = standard.LoadState(p)
	if st.Commit != newer {
		t.Fatalf("unpinned sync at %s, want %s", st.Commit, newer)
	}
	uc, _ = userconfig.LoadFrom(p)
	if uc.Standard.Repo != "" || uc.Standard.Ref != "" {
		t.Fatalf("unpin left %+v", uc.Standard)
	}

	if _, _, err := syncOut(t, p, standard.SyncOptions{Unpin: true, Ref: "stable"}); standard.ExitCodeOf(err) != 1 {
		t.Errorf("--unpin with --ref: %v", err)
	}
}

func TestSyncFailureAndDryRunKeepConfig(t *testing.T) {
	_, p := stdEnv(t)
	r := newStdRepo(t, "")
	mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})
	cfgBefore := snapshotFile(p.UserConfig())
	stateBefore := snapshotFile(p.StateFile())
	cur := treeSums(t, p.StandardCurrent())
	prev := runGitT(t, r.work, "rev-parse", "HEAD")

	_, errs, err := syncOut(t, p, standard.SyncOptions{Repo: r.URL, Ref: "no-such-branch"})
	if standard.ExitCodeOf(err) != standard.ExitRefMissing || !strings.Contains(err.Error(), "ref 'no-such-branch'를 찾을 수 없습니다.") {
		t.Fatalf("missing ref: %v\n%s", err, errs)
	}
	if !strings.HasSuffix(err.Error(), "기존 설정 유지: "+prev[:12]) {
		t.Errorf("suffix: %q", err.Error())
	}

	r.commit("change", func(dir string) {
		editFile(t, filepath.Join(dir, "k9s", "aliases.yaml"), "dp: apps/v1/deployments", "dp: apps/v1/deployments\n  rs: apps/v1/replicasets")
	})
	out, _, err := syncOut(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "변경 요약(dry-run): "+prev[:12]) || !strings.Contains(out, "k9s 파일 변경: k9s/aliases.yaml") {
		t.Errorf("dry-run output:\n%s", out)
	}
	if snapshotFile(p.UserConfig()) != cfgBefore || snapshotFile(p.StateFile()) != stateBefore || !sameTree(cur, treeSums(t, p.StandardCurrent())) {
		t.Error("failed sync or --dry-run changed config.yaml, state.json or current/")
	}
	noLeftovers(t, p)
}

func TestSyncRefArguments(t *testing.T) {
	_, p := stdEnv(t)
	r := newStdRepo(t, "")
	cases := []struct {
		repo, ref, want string
	}{
		{r.URL, "abc1234", "전체 커밋 SHA(40자리 또는 64자리)를 지정하세요."},
		{r.URL, "-c", "'-'로 시작할 수 없습니다"},
		{"--upload-pack=touch", "stable", "'-'로 시작할 수 없습니다"},
	}
	for _, c := range cases {
		_, _, err := syncOut(t, p, standard.SyncOptions{Repo: c.repo, Ref: c.ref})
		if standard.ExitCodeOf(err) != 1 || !strings.Contains(err.Error(), c.want) || !strings.HasSuffix(err.Error(), "기존 설정 없음") {
			t.Errorf("%s %s: %v", c.repo, c.ref, err)
		}
	}
	// Full 40/64-hex refs are accepted as SHAs; one missing from the
	// repository (or of the other object format) is "ref 없음" (exit 12).
	for _, sha := range []string{strings.Repeat("ab", 32), strings.Repeat("1", 40)} {
		_, _, err := syncOut(t, p, standard.SyncOptions{Repo: r.URL, Ref: sha})
		if standard.ExitCodeOf(err) != standard.ExitRefMissing || !strings.HasPrefix(err.Error(), "ref '"+sha+"'를 찾을 수 없습니다.") {
			t.Errorf("%s: %d %v", sha[:8], standard.ExitCodeOf(err), err)
		}
	}
	if _, err := os.Stat(p.StandardCurrent()); !errors.Is(err, os.ErrNotExist) {
		t.Error("current/ created by a failed sync")
	}
	noLeftovers(t, p)
}

func TestSyncValidationFailuresKeepCurrent(t *testing.T) {
	_, p := stdEnv(t)
	r := newStdRepo(t, "")
	prevVersion := buildinfo.Version
	buildinfo.Version = "0.5.0"
	t.Cleanup(func() { buildinfo.Version = prevVersion })
	mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})
	good := runGitT(t, r.work, "rev-parse", "HEAD")
	cur := treeSums(t, p.StandardCurrent())
	state := snapshotFile(p.StateFile())
	kube := snapshotFile(p.Kubeconfig())

	put := func(rel, content string) func(string) {
		return func(dir string) {
			path := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	cases := map[string]func(string){
		"unknown field": func(dir string) {
			editFile(t, filepath.Join(dir, "clusters.yaml"), "    region: us-west-2", "    region: us-west-2\n    bogus: true")
		},
		"duplicate name": func(dir string) { editFile(t, filepath.Join(dir, "clusters.yaml"), "name: beta", "name: alpha") },
		"broken yaml":    put("k9s/hotkeys.yaml", "hotKeys: [\n"),
		"min version": func(dir string) {
			editFile(t, filepath.Join(dir, "dkctl.yaml"), "minDkctlVersion: 0.1.0", "minDkctlVersion: 9.0.0")
		},
		"endpoint": func(dir string) {
			editFile(t, filepath.Join(dir, "clusters.yaml"), "FEDCBA9876543210FEDCBA9876543210.yl4.us-west-2.eks.amazonaws.com", "api.example.com")
		},
		"missing skin": func(dir string) { _ = os.Remove(filepath.Join(dir, "k9s", "skins", "dkctl-rw.yaml")) },
		"symlink": func(dir string) {
			if err := os.Symlink("../../../../etc/hosts", filepath.Join(dir, "k9s", "skins", "x.yaml")); err != nil {
				t.Skip(err)
			}
		},
		"duplicate plugin": put("k9s/plugins/zz.yaml", "plugins:\n  pod-describe:\n    shortCut: Shift-Z\n    description: dup\n    scopes: [pods]\n    command: kubectl\n"),
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r.commit("bad: "+name, mutate)
			_, errs, err := syncOut(t, p, standard.SyncOptions{})
			if standard.ExitCodeOf(err) != standard.ExitValidation || !strings.HasPrefix(err.Error(), "표준 설정 검증 실패: ") {
				t.Fatalf("got %v\n%s", err, errs)
			}
			if !strings.HasSuffix(err.Error(), "기존 설정 유지: "+good[:12]) {
				t.Errorf("suffix: %q", err.Error())
			}
			if !sameTree(cur, treeSums(t, p.StandardCurrent())) || snapshotFile(p.StateFile()) != state || snapshotFile(p.Kubeconfig()) != kube {
				t.Error("current/, state.json or kubeconfig changed")
			}
			noLeftovers(t, p)
			// Revert the work tree to the good commit for the next case.
			runGitT(t, r.work, "reset", "--quiet", "--hard", good)
			runGitT(t, r.work, "clean", "-fdq")
			runGitT(t, r.work, "push", "--quiet", "--force", "origin", "stable")
		})
	}
}

func TestSyncSignatureDisabledWarns(t *testing.T) {
	_, p := stdEnv(t)
	// An empty override file disables verification whatever the embedded
	// allowed_signers holds (unset would mean "use the embedded file").
	empty := filepath.Join(t.TempDir(), "allowed_signers")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(standard.EnvTestAllowedSigners, empty)
	r := newStdRepo(t, "")
	_, errs := mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})
	if !strings.Contains(errs, "서명을 확인하지 않습니다") {
		t.Errorf("missing disabled-verification warning: %q", errs)
	}
}

func TestSyncDangerousChangeBlock(t *testing.T) {
	_, p := stdEnv(t)
	r := newStdRepo(t, "")
	mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})
	r.commit("risky", func(dir string) {
		cl := filepath.Join(dir, "clusters.yaml")
		editFile(t, cl, "0123456789ABCDEF0123456789ABCDEF.gr7", "00000000000000000000000000000000.gr7")
		editFile(t, cl, `accountId: "123456789012"`, `accountId: "210987654321"`)
		// alpha takes beta's (valid) CA certificate.
		data := snapshotFile(cl)
		var cas []string
		for _, line := range strings.Split(data, "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "certificateAuthorityData: "); ok {
				cas = append(cas, v)
			}
		}
		if len(cas) != 2 {
			t.Fatalf("fixture CAs: %d", len(cas))
		}
		editFile(t, cl, cas[0], cas[1])
		editFile(t, filepath.Join(dir, "k9s", "plugins", "common.yaml"), "- describe", "- delete")
	})
	for _, dry := range []bool{true, false} {
		_, errs := mustSync(t, p, standard.SyncOptions{DryRun: dry})
		for _, want := range []string{
			standard.SecurityHeader,
			"클러스터 alpha: endpoint 변경",
			"클러스터 alpha: accountId 변경 (123456789012 → 210987654321)",
			"클러스터 alpha: certificateAuthorityData 변경",
			"플러그인 변경: plugins/pod-describe",
		} {
			if !strings.Contains(errs, want) {
				t.Errorf("dry-run=%v: stderr lacks %q:\n%s", dry, want, errs)
			}
		}
	}
}

func TestSyncRenameFailureRollsBack(t *testing.T) {
	_, p := stdEnv(t)
	r := newStdRepo(t, "")
	mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})
	cur := treeSums(t, p.StandardCurrent())
	state := snapshotFile(p.StateFile())
	r.commit("next", func(dir string) {
		editFile(t, filepath.Join(dir, "k9s", "aliases.yaml"), "sec: v1/secrets", "sec: v1/secrets\n  no: v1/nodes")
	})

	prev := fsutil.RenameFunc
	fsutil.RenameFunc = func(oldpath, newpath string) error {
		if strings.HasPrefix(filepath.Base(oldpath), ".staging-") {
			return errors.New("injected rename failure")
		}
		return os.Rename(oldpath, newpath)
	}
	t.Cleanup(func() { fsutil.RenameFunc = prev })

	_, _, err := syncOut(t, p, standard.SyncOptions{})
	if standard.ExitCodeOf(err) != 1 || !strings.Contains(err.Error(), "injected rename failure") {
		t.Fatalf("got %v", err)
	}
	if !sameTree(cur, treeSums(t, p.StandardCurrent())) || snapshotFile(p.StateFile()) != state {
		t.Error("rollback did not restore current/ or state.json changed")
	}
	noLeftovers(t, p)
}

func TestRecoverStandardInterruptions(t *testing.T) {
	_, p := stdEnv(t)
	r := newStdRepo(t, "")
	mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})
	cur := treeSums(t, p.StandardCurrent())
	old := filepath.Join(p.StandardDir(), ".old-1700000000")

	// 1. Died between the two renames: current/ missing, .old-* present.
	if err := os.Rename(p.StandardCurrent(), old); err != nil {
		t.Fatal(err)
	}
	var errs strings.Builder
	if err := standard.Recover(p, &errs); err != nil {
		t.Fatal(err)
	}
	if !sameTree(cur, treeSums(t, p.StandardCurrent())) || !strings.Contains(errs.String(), "복구") {
		t.Fatalf("case 1 not recovered: %q", errs.String())
	}

	// 2. Died after success but before removing .old-*.
	copyDir(t, p.StandardCurrent(), old)
	if err := standard.Recover(p, &errs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Error("case 2: .old-* kept")
	}

	// 3. Staging and verify leftovers are removed whatever their age:
	// recovery holds the lock, so no running sync owns them (6.2.6 only
	// requires the ones older than 24 hours).
	stale := filepath.Join(p.StandardDir(), ".staging-111")
	fresh := filepath.Join(p.StandardDir(), ".staging-222")
	verify := filepath.Join(p.StandardDir(), ".verify-333")
	for _, d := range []string{stale, fresh, verify} {
		if err := os.MkdirAll(filepath.Join(d, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(stale, past, past); err != nil {
		t.Fatal(err)
	}
	if err := standard.Recover(p, &errs); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{stale, fresh, verify} {
		if _, err := os.Stat(d); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("case 3: %s kept", filepath.Base(d))
		}
	}
	// A staging directory of a sync that holds the lock is left alone.
	l, err := standard.Lock(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fresh, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := standard.Recover(p, &errs); err != nil {
		t.Fatal(err)
	}
	l.Unlock()
	if _, err := os.Stat(fresh); err != nil {
		t.Error("case 3: staging of a running sync removed")
	}
	_ = os.RemoveAll(fresh)
}

func TestApplyDetectsLocalTamper(t *testing.T) {
	_, p := stdEnv(t)
	r := newStdRepo(t, "")
	mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})
	editFile(t, filepath.Join(p.StandardCurrent(), "clusters.yaml"), "description: \"test cluster with ro access only\"", "description: \"edited\"")
	_, err := standard.Apply(p, standard.ApplyOptions{})
	want := "표준 설정 파일이 동기화 이후 로컬에서 변경되었습니다: clusters.yaml. 'dkctl config sync'로 다시 받으세요."
	if err == nil || err.Error() != want || standard.ExitCodeOf(err) != 1 {
		t.Fatalf("got %v", err)
	}
}

func TestApplyPreservesUserKubeconfigState(t *testing.T) {
	e, p := stdEnv(t)
	r := newStdRepo(t, "")
	mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})

	cfg, err := clientcmd.LoadFromFile(p.Kubeconfig())
	if err != nil {
		t.Fatal(err)
	}
	cfg.CurrentContext = "alpha-rw"
	cfg.Contexts["alpha-ro"].Namespace = "team-x"
	cfg.Clusters["mine"] = &clientcmdapi.Cluster{Server: "https://127.0.0.1:1"}
	cfg.AuthInfos["mine"] = &clientcmdapi.AuthInfo{Token: "not-a-real-token"}
	cfg.Contexts["mine"] = &clientcmdapi.Context{Cluster: "mine", AuthInfo: "mine"}
	if err := clientcmd.WriteToFile(*cfg, p.Kubeconfig()); err != nil {
		t.Fatal(err)
	}
	if _, err := standard.Apply(p, standard.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	mustSync(t, p, standard.SyncOptions{})
	got, err := clientcmd.LoadFromFile(p.Kubeconfig())
	if err != nil {
		t.Fatal(err)
	}
	if got.CurrentContext != "alpha-rw" || got.Contexts["alpha-ro"].Namespace != "team-x" || got.Contexts["mine"] == nil {
		t.Fatalf("not preserved: current=%q ns=%q mine=%v", got.CurrentContext, got.Contexts["alpha-ro"].Namespace, got.Contexts["mine"] != nil)
	}

	// current-context pointing at a context of the user's own kubeconfig
	// (seeded by AssertUntouched) survives apply.
	got.CurrentContext = "user-ctx"
	if err := clientcmd.WriteToFile(*got, p.Kubeconfig()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.UserKubeconfig); err != nil {
		t.Fatal(err)
	}
	if _, err := standard.Apply(p, standard.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := clientcmd.LoadFromFile(p.Kubeconfig()); got.CurrentContext != "user-ctx" {
		t.Errorf("user current-context replaced by %q", got.CurrentContext)
	}
}

func TestSyncConcurrentLock(t *testing.T) {
	_, p := stdEnv(t)
	r := newStdRepo(t, "")
	mustSync(t, p, standard.SyncOptions{Repo: r.URL, Ref: "stable"})

	l, err := standard.Lock(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = syncOut(t, p, standard.SyncOptions{LockWait: 200 * time.Millisecond})
	if standard.ExitCodeOf(err) != 1 || !strings.Contains(err.Error(), "다른 sync가 진행 중") {
		l.Unlock()
		t.Fatalf("second sync: %v", err)
	}

	// apply waits for the lock instead of failing.
	var wg sync.WaitGroup
	var applyErr error
	start := time.Now()
	var elapsed time.Duration
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, applyErr = standard.Apply(p, standard.ApplyOptions{})
		elapsed = time.Since(start)
	}()
	time.Sleep(400 * time.Millisecond)
	l.Unlock()
	wg.Wait()
	if applyErr != nil || elapsed < 400*time.Millisecond {
		t.Fatalf("apply: err=%v elapsed=%v", applyErr, elapsed)
	}
}
