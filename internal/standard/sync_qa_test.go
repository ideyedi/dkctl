// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/logx"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

// syncCapture runs Sync and returns stdout, stderr and the error.
func syncCapture(t *testing.T, ctx context.Context, p home.Paths, opts SyncOptions) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	opts.Stdout, opts.Stderr = &out, &errb
	_, err := Sync(ctx, p, opts)
	return out.String(), errb.String(), err
}

func noStagingLeft(t *testing.T, p home.Paths) {
	t.Helper()
	entries, _ := os.ReadDir(p.StandardDir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagingPrefix) || strings.HasPrefix(e.Name(), verifyPrefix) {
			t.Errorf("leftover %s", e.Name())
		}
	}
}

// commitIn commits every change of the work tree dir.
func commitIn(t *testing.T, dir, msg string) string {
	t.Helper()
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", msg)
	return gitT(t, dir, "rev-parse", "HEAD")
}

// TestSyncLocalPathOutput checks that a local-path repository prints no
// git chatter (Cloning into <staging>, the --depth warning) and that an
// unclassified git failure is reported once.
func TestSyncLocalPathOutput(t *testing.T) {
	p, _ := syncSetup(t)
	repo := newFixtureRepo(t)
	out, errs, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: repo, Ref: "stable"})
	if err != nil {
		t.Fatalf("sync: %v\n%s", err, errs)
	}
	for _, bad := range []string{"Cloning into", "--depth", stagingPrefix} {
		if strings.Contains(errs, bad) {
			t.Errorf("stderr shows %q: %s", bad, errs)
		}
	}
	if !strings.Contains(errs, "표준 설정 저장소 받는 중: "+repo+" (stable)…") || !strings.Contains(out, "표준 설정 동기화 완료") {
		t.Errorf("out %q err %q", out, errs)
	}

	_, errs, err = syncCapture(t, t.Context(), p, SyncOptions{Repo: repo, Ref: "nosuch"})
	if ExitCodeOf(err) != ExitRefMissing || strings.Contains(errs, "Cloning into") || strings.Contains(errs, "--depth") {
		t.Errorf("missing ref: %v / %q", err, errs)
	}

	missing := filepath.Join(t.TempDir(), "nope.git")
	_, errs, err = syncCapture(t, t.Context(), p, SyncOptions{Repo: fileURLForTest(missing), Ref: "stable"})
	// git's specific cause is kept, not only its generic last line, and
	// each line is shown once.
	if ExitCodeOf(err) != ExitGeneric || strings.Count(errs+err.Error(), "does not appear to be a git repository") != 1 || strings.Count(errs+err.Error(), "Could not read from remote") != 1 {
		t.Errorf("git error not shown exactly once: %v / %q", err, errs)
	}
	_, _, err = syncCapture(t, t.Context(), p, SyncOptions{Repo: missing, Ref: "stable"})
	if err == nil || !strings.HasPrefix(err.Error(), "로컬 저장소 경로를 찾을 수 없습니다: "+missing) {
		t.Errorf("missing local path: %v", err)
	}
	noStagingLeft(t, p)
}

func TestSyncTagObjectSHA(t *testing.T) {
	p, _ := syncSetup(t)
	repo := newFixtureRepo(t)
	gitT(t, repo, "tag", "-a", "-m", "release", "v1.0.0")
	tagObj := gitT(t, repo, "rev-parse", "v1.0.0")
	_, _, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: fileURLForTest(repo), Ref: tagObj})
	if ExitCodeOf(err) != ExitRefMissing || !strings.Contains(err.Error(), "태그 객체입니다") || !strings.Contains(err.Error(), "^{commit}") {
		t.Errorf("got %v", err)
	}
}

func TestSyncPinnedRefHint(t *testing.T) {
	p, url := syncSetup(t)
	if _, _, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: url, Ref: "stable"}); err != nil {
		t.Fatal(err)
	}
	other := newFixtureRepo(t)
	gitT(t, other, "branch", "-m", "stable", "main")
	_, _, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: fileURLForTest(other)})
	if ExitCodeOf(err) != ExitRefMissing || !strings.HasPrefix(err.Error(), "ref 'stable'를 찾을 수 없습니다. config.yaml에 고정된 ref입니다.") || !strings.Contains(err.Error(), "--unpin") {
		t.Errorf("got %v", err)
	}
}

// TestSyncInterrupted checks that a cancelled sync (Ctrl-C, SIGTERM)
// returns the usual failure with the kept commit and removes its staging
// directory.
func TestSyncInterrupted(t *testing.T) {
	p, url := syncSetup(t)
	if _, _, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: url, Ref: "stable"}); err != nil {
		t.Fatal(err)
	}
	st, _ := LoadState(p)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err := syncCapture(t, ctx, p, SyncOptions{})
	if err == nil || err.Error() != "표준 설정 동기화가 중단되었습니다.\n기존 설정 유지: "+short(st.Commit) {
		t.Errorf("got %v", err)
	}
	noStagingLeft(t, p)
}

// TestSyncCaseCollision checks that paths differing only in case fail
// validation on every OS (a case-insensitive checkout keeps one of them).
func TestSyncCaseCollision(t *testing.T) {
	p, _ := syncSetup(t)
	repo := newFixtureRepo(t)
	for _, name := range []string{"k9s/plugins/Dup.yaml", "k9s/plugins/dup.yaml"} {
		blob := gitTIn(t, repo, []byte("plugins: {}\n"), "hash-object", "-w", "--stdin")
		gitT(t, repo, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+name)
	}
	gitT(t, repo, "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "collide")
	_, _, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: fileURLForTest(repo), Ref: "stable"})
	if ExitCodeOf(err) != ExitValidation || !strings.Contains(err.Error(), "k9s/plugins/Dup.yaml, k9s/plugins/dup.yaml") {
		t.Errorf("got %v", err)
	}
	if c := caseCollisions([]string{"K9s/a.yaml", "k9s/b.yaml", "x"}); len(c) != 1 || c[0] != "K9s, k9s" {
		t.Errorf("directory collision: %v", c)
	}
}

func TestSyncRestrictsPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	p, url := syncSetup(t)
	if _, _, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: url, Ref: "stable"}); err != nil {
		t.Fatal(err)
	}
	_ = filepath.Walk(p.StandardCurrent(), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		want := os.FileMode(0o600)
		if info.IsDir() {
			want = 0o700
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s: %v, want %v", path, info.Mode().Perm(), want)
		}
		return nil
	})
}

// TestSyncKeepsUserConfig checks that --ref/--repo/--unpin only change
// standard.repo/ref in config.yaml and keep comments and key order.
func TestSyncKeepsUserConfig(t *testing.T) {
	p, url := syncSetup(t)
	orig := "# my personal settings\napiVersion: dkctl/v1\nkind: UserConfig\nprofiles: # personal profile\n  alpha:\n    ro: my-ro\nstandard:\n  repo: \"\"\n  ref: \"\"\n"
	writeFile(t, p.UserConfig(), orig)
	if _, errs, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: url, Ref: "stable"}); err != nil {
		t.Fatalf("%v\n%s", err, errs)
	}
	got, _ := os.ReadFile(p.UserConfig())
	want := strings.Replace(strings.Replace(orig, `repo: ""`, "repo: "+url, 1), `ref: ""`, "ref: stable", 1)
	if string(got) != want {
		t.Errorf("config.yaml:\n%s\nwant:\n%s", got, want)
	}
	uc, err := userconfig.LoadFrom(p)
	if err != nil || uc.Profiles["alpha"].RO != "my-ro" {
		t.Errorf("%+v %v", uc, err)
	}
}

// TestSyncSummaryAndNotices checks the cluster change line of a real sync
// and that current-context notices only appear once the sync succeeded.
func TestSyncSummaryAndNotices(t *testing.T) {
	p, _ := syncSetup(t)
	repo := newFixtureRepo(t)
	url := fileURLForTest(repo)
	failingApply(t)
	_, errs, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: url, Ref: "stable"})
	if err == nil || strings.Contains(errs, "현재 컨텍스트를") {
		t.Errorf("failed first sync: %v / %q", err, errs)
	}
	applyFunc = Apply
	_, errs, err = syncCapture(t, t.Context(), p, SyncOptions{Repo: url, Ref: "stable"})
	if err != nil || !strings.Contains(errs, "현재 컨텍스트를") || !strings.Contains(errs, "alpha-ro") {
		t.Fatalf("sync: %v / %q", err, errs)
	}
	data, _ := os.ReadFile(filepath.Join(repo, "clusters.yaml"))
	writeFile(t, filepath.Join(repo, "clusters.yaml"), string(data[:strings.Index(string(data), "  - name: beta")]))
	_ = os.RemoveAll(filepath.Join(repo, "k9s", "clusters", "beta"))
	commitIn(t, repo, "drop beta")
	out, errs, err := syncCapture(t, t.Context(), p, SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "클러스터 삭제: beta\n표준 설정 동기화 완료") || !strings.Contains(errs, "클러스터 삭제: beta (지워지는 dkctl 컨텍스트: beta-ro)\n") {
		t.Errorf("out %q err %q", out, errs)
	}
}

// TestSyncRollbackHint checks the advice when even the re-apply of the
// previous standard fails, and that an error is not repeated.
func TestSyncRollbackHint(t *testing.T) {
	p, url := syncSetup(t)
	if _, _, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: url, Ref: "stable"}); err != nil {
		t.Fatal(err)
	}
	prev := applyFunc
	t.Cleanup(func() { applyFunc = prev })

	calls := 0
	applyFunc = func(home.Paths, ApplyOptions) (*ApplyResult, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("new content broken")
		}
		return nil, errors.New("broken kubeconfig")
	}
	_, _, err := syncCapture(t, t.Context(), p, SyncOptions{})
	if err == nil || !strings.Contains(err.Error(), "표준 설정 적용 실패: new content broken\n이전 설정 재적용도 실패했습니다: broken kubeconfig. 위 오류를 해결한 뒤 'dkctl config apply'를 실행하세요.") {
		t.Errorf("got %v", err)
	}

	// The same error twice is shown once.
	applyFunc = func(home.Paths, ApplyOptions) (*ApplyResult, error) { return nil, errors.New("broken kubeconfig") }
	_, _, err = syncCapture(t, t.Context(), p, SyncOptions{})
	if err == nil || strings.Count(err.Error(), "broken kubeconfig") != 1 || !strings.Contains(err.Error(), "이전 설정 재적용도 같은 오류로 실패했습니다. 위 오류를 해결한 뒤 'dkctl config apply'를 실행하세요.") {
		t.Errorf("same error: %v", err)
	}
}

// TestSyncRollbackCorruptKubeconfig checks that an unparseable dkctl
// kubeconfig gives one concise failure: its recovery hint once, no
// re-apply (it would fail the same way) and no extra apply advice.
func TestSyncRollbackCorruptKubeconfig(t *testing.T) {
	p, _ := syncSetup(t)
	repo := newFixtureRepo(t)
	url := fileURLForTest(repo)
	if _, _, err := syncCapture(t, t.Context(), p, SyncOptions{Repo: url, Ref: "stable"}); err != nil {
		t.Fatal(err)
	}
	cur := mustManifest(t, p.StandardCurrent())
	writeFile(t, p.Kubeconfig(), "apiVersion: v1\nkind: Config\ncontexts: {{{\n")
	writeFile(t, filepath.Join(repo, "aws", "config.example"), "# changed\n")
	commitIn(t, repo, "change")
	_, _, err := syncCapture(t, t.Context(), p, SyncOptions{})
	if err == nil {
		t.Fatal("sync with a corrupt kubeconfig succeeded")
	}
	msg := err.Error()
	if strings.Count(msg, kubeconfig.RecoveryHint(p.Kubeconfig())) != 1 || strings.Contains(msg, "재적용") || strings.Contains(msg, "위 오류를 해결한 뒤") {
		t.Errorf("message: %s", msg)
	}
	if !strings.HasPrefix(msg, "표준 설정 적용 실패: 기존 dkctl kubeconfig를 해석할 수 없습니다") || !strings.Contains(msg, "기존 설정 유지: ") {
		t.Errorf("message: %s", msg)
	}
	if got := mustManifest(t, p.StandardCurrent()); !maps.Equal(got, cur) {
		t.Error("current/ not restored")
	}
}

// TestSyncDebugLog checks that --log-level debug shows the git calls with
// redacted URLs.
func TestSyncDebugLog(t *testing.T) {
	var buf bytes.Buffer
	logx.SetOutput(&buf)
	if err := logx.SetLevel("debug"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		logx.SetOutput(os.Stderr)
		_ = logx.SetLevel("warn")
	})
	gitBin := requireGitT(t)
	_, _ = runGit(t.Context(), gitBin, gitCall{Args: []string{"ls-remote"}, Pos: []string{"https://user:secret@127.0.0.1:1/r.git"}, Timeout: 5e9})
	log := buf.String()
	if !strings.Contains(log, "ls-remote") || !strings.Contains(log, "https://***@127.0.0.1:1/r.git") || strings.Contains(log, "secret") {
		t.Errorf("log: %s", log)
	}
}

func TestVerifyTempDirUnderStandard(t *testing.T) {
	gitBin := requireGitT(t)
	newHome(t)
	repo := newFixtureRepo(t)
	raw := gitT(t, repo, "cat-file", "commit", "HEAD") + "\n"
	ssh := "-----BEGIN SSH SIGNATURE-----\nU1NIU0lH\n-----END SSH SIGNATURE-----"
	signed := gitTIn(t, repo, []byte(signedRaw(raw, "gpgsig", ssh)), "hash-object", "-t", "commit", "-w", "--stdin")
	gitT(t, repo, "update-ref", "HEAD", signed)
	isolateGitConfig(t, "")
	setAllowedSigners(t, []byte("owner namespaces=\"git\" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\n"))
	parent := filepath.Join(t.TempDir(), "standard")
	var stderr strings.Builder
	// The temporary allowed_signers goes below parent: a missing parent
	// makes the call fail before git runs.
	if err := verifySignature(t.Context(), gitBin, repo, signed, parent, &stderr); err == nil || ExitCodeOf(err) == ExitSignature {
		t.Errorf("missing parent: %v", err)
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verifySignature(t.Context(), gitBin, repo, signed, parent, &stderr); ExitCodeOf(err) != ExitSignature {
		t.Errorf("bad signature: %v", err)
	}
	if entries, _ := os.ReadDir(parent); len(entries) != 0 {
		t.Errorf("leftover in %s: %v", parent, entries)
	}
}
