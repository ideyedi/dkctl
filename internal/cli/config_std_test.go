// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/standard"
	"github.com/ideyedi/dkctl/test/testenv"
)

// stdSyncedHome installs the standard fixture into an isolated dkctl home
// the way a successful `config sync --repo <repo> --ref stable` leaves it
// (current/, state.json with the manifest, the config.yaml pin), then runs
// `config apply`. It does not run sync: sync verifies the commit signature
// against the embedded trust/allowed_signers, which these tests cannot
// replace (only dkctltest builds can), so they keep running once the owner
// commits a key. Sync itself is covered by internal/standard and the
// integration tests.
func stdSyncedHome(t *testing.T) (home.Paths, string) {
	t.Helper()
	e := testenv.New(t)
	p := home.Paths{Root: e.DkctlHome}
	stdSetExecutable(t, filepath.Join(e.Root, "bin", "dkctl"))
	repo := filepath.Join(e.Root, "repo")
	src := filepath.Join(testenv.ModuleRoot(t), "test", "testdata", "standard-repo")
	cur := p.StandardCurrent()
	files := map[string]string{}
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(cur, rel), 0o700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		files[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return os.WriteFile(filepath.Join(cur, rel), data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := json.Marshal(standard.State{
		FormatVersion: standard.StateFormatVersion,
		Repo:          repo,
		Ref:           "stable",
		Commit:        "0123456789abcdef0123456789abcdef01234567",
		SyncedAt:      time.Now().UTC(),
		SchemaVersion: 1,
		DkctlVersion:  "dev",
		Files:         files,
	})
	if err != nil {
		t.Fatal(err)
	}
	testenv.WriteFile(t, p.StateFile(), string(st))
	testenv.WriteFile(t, p.UserConfig(), "standard:\n  repo: "+repo+"\n  ref: stable\n")
	if out, errs, code := run(t, "config", "apply"); code != 0 {
		t.Fatalf("apply: %d\n%s\n%s", code, out, errs)
	}
	return p, repo
}

func stdSetExecutable(t *testing.T, exe string) {
	t.Helper()
	prev := kubeconfig.ExecutableFunc
	kubeconfig.ExecutableFunc = func() (string, error) { return exe, nil }
	t.Cleanup(func() { kubeconfig.ExecutableFunc = prev })
}

func TestConfigCommandsHelp(t *testing.T) {
	app := &App{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}}
	cfg := newConfigCmd(app)
	if cfg.Short != "표준 설정 동기화와 적용 관리" {
		t.Errorf("config Short %q", cfg.Short)
	}
	for _, c := range cfg.Commands() {
		if (c.Name() == "sync" || c.Name() == "apply") && !strings.Contains(c.Example, "dkctl config "+c.Name()) {
			t.Errorf("%s has no example", c.Name())
		}
		// Flags appear in the Flags section; the usage line must not
		// repeat them ("sync [--ref REF] … [flags]").
		if strings.Contains(c.Use, "--") {
			t.Errorf("%s: Use %q lists flags", c.Name(), c.Use)
		}
	}
}

// TestConfigPathIsReadOnly checks that `config path` runs no recovery.
func TestConfigPathIsReadOnly(t *testing.T) {
	e := testenv.New(t)
	old := filepath.Join(e.DkctlHome, "standard", ".old-100")
	testenv.WriteFile(t, filepath.Join(old, "clusters.yaml"), "x")
	out, errs, code := run(t, "config", "path")
	if code != 0 || errs != "" || !strings.Contains(out, e.DkctlHome) {
		t.Fatalf("code %d out %q err %q", code, out, errs)
	}
	if _, err := os.Stat(old); err != nil {
		t.Errorf("config path touched standard/: %v", err)
	}
}

func TestConfigApplyAndStatus(t *testing.T) {
	_, repo := stdSyncedHome(t)

	// The command-path warning asks for the apply being run: not shown.
	stdSetExecutable(t, filepath.Join(t.TempDir(), "moved", "dkctl"))
	alt := filepath.Join(t.TempDir(), "alt")
	out, errs, code := run(t, "config", "apply", "--k9s-dir", alt)
	if code != 0 || strings.Contains(errs, "실행 파일 경로") || !strings.Contains(out, "k9s:        "+alt) {
		t.Fatalf("apply: %d out %q err %q", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(alt, ".dkctl-managed.json")); err != nil {
		t.Errorf("alternate k9s dir not rendered: %v", err)
	}

	out, _, code = run(t, "config", "status")
	if code != 0 || !strings.Contains(out, "\npinned:      고정됨 (해제: dkctl config sync --unpin): repo="+repo+" ref=stable\n") {
		t.Errorf("status: %d %s", code, out)
	}
}

// TestConfigStatusFormat pins the `config status` layout: one label style
// in one column, "오늘" for a same-day sync, and the spec 6.2.4 wording of
// the pin ("고정됨 (해제: dkctl config sync --unpin)") and of an unreachable
// remote ("원격 확인 불가").
func TestConfigStatusFormat(t *testing.T) {
	p, repo := stdSyncedHome(t)
	out, _, code := run(t, "config", "status", "--check-remote")
	if code != 0 {
		t.Fatalf("status: %d\n%s", code, out)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	labels := []string{"repo", "ref", "commit", "syncedAt", "appliedAt", "clusters", "k9sFiles", "overrides", "pinned", "remote"}
	if len(lines) != len(labels) {
		t.Fatalf("lines:\n%s", out)
	}
	for i, l := range labels {
		if want := l + ":" + strings.Repeat(" ", 13-len(l)-1); !strings.HasPrefix(lines[i], want) || lines[i][13] == ' ' {
			t.Errorf("line %d: %q, want label %q in a 13-column field", i, lines[i], l)
		}
	}
	for _, want := range []string{
		"repo:        " + repo,
		"ref:         stable",
		"commit:      0123456789abcdef0123456789abcdef01234567",
		"clusters:    2",
		"overrides:   없음",
		"pinned:      고정됨 (해제: dkctl config sync --unpin): repo=" + repo + " ref=stable",
		// The pinned repository path does not exist.
		"remote:      원격 확인 불가 (로컬 저장소 경로를 찾을 수 없습니다: " + repo + ")",
	} {
		if !strings.Contains(out, "\n"+want) && !strings.HasPrefix(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if !strings.Contains(lines[3], " (오늘)") || strings.Contains(out, "0일 전") {
		t.Errorf("syncedAt: %q", lines[3])
	}
	if n := strings.TrimSpace(strings.TrimPrefix(lines[6], "k9sFiles:")); n == "0" || n == "" {
		t.Errorf("k9sFiles: %q", lines[6])
	}

	// Not synced, but pinned.
	if err := os.Remove(p.StateFile()); err != nil {
		t.Fatal(err)
	}
	out, _, _ = run(t, "config", "status")
	if want := "표준 설정: 동기화 안 됨 ('dkctl config sync'를 실행하세요)\npinned:      고정됨 (해제: dkctl config sync --unpin): repo=" + repo + " ref=stable\n"; out != want {
		t.Errorf("unsynced:\n%s\nwant:\n%s", out, want)
	}
}

// TestStdAge checks the days-since-sync wording.
func TestStdAge(t *testing.T) {
	for days, want := range map[int]string{0: "오늘", -1: "오늘", 1: "1일 전", 8: "8일 전"} {
		if got := stdAge(days); got != want {
			t.Errorf("%d: %q, want %q", days, got, want)
		}
	}
}

// TestConfigPathAndSyncWarnCommandPath checks the 6.1.3 warning of the
// `config *` commands: config path (read-only) and config sync print it on
// stderr when the kubeconfig records another dkctl executable.
func TestConfigPathAndSyncWarnCommandPath(t *testing.T) {
	p, _ := stdSyncedHome(t)
	moved := filepath.Join(t.TempDir(), "moved", "dkctl")
	stdSetExecutable(t, moved)
	warn := "경고: dkctl kubeconfig에 기록된 실행 파일 경로가 지금 실행한 dkctl과 다릅니다"

	out, errs, code := run(t, "config", "path")
	if code != 0 || !strings.Contains(out, p.Root) || !strings.Contains(errs, warn) || !strings.Contains(errs, moved) {
		t.Errorf("config path: %d out %q err %q", code, out, errs)
	}

	// A sync that fails early (the repository is a plain directory, not a
	// git repository) still warns.
	plain := t.TempDir()
	testenv.WriteFile(t, filepath.Join(plain, "clusters.yaml"), "clusters: []\n")
	_, errs, code = run(t, "config", "sync", "--repo", plain, "--ref", "stable", "--dry-run")
	if code != 1 || !strings.Contains(errs, warn) || !strings.Contains(errs, "git 저장소가 아닙니다: "+plain) {
		t.Errorf("config sync: %d err %q", code, errs)
	}
}

func TestAutoApplyForTUILockAndNotices(t *testing.T) {
	p, _ := stdSyncedHome(t)
	var errb bytes.Buffer
	prevErr, prevWait := stdTUIStderr, stdTUILockWait
	stdTUIStderr, stdTUILockWait = &errb, 200*time.Millisecond
	t.Cleanup(func() { stdTUIStderr, stdTUILockWait = prevErr, prevWait })

	if err := os.RemoveAll(p.K9sDir()); err != nil {
		t.Fatal(err)
	}
	l, err := standard.Lock(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = autoApplyForTUI(p, p.K9sDir())
	l.Unlock()
	if err == nil || err.Error() != "다른 dkctl 작업(sync/apply)이 진행 중입니다. 잠시 후 다시 실행하세요." {
		t.Errorf("locked: %v", err)
	}
	if !strings.Contains(errb.String(), "다른 dkctl 작업(sync/apply)이 끝나기를 기다리는 중입니다") {
		t.Errorf("no waiting notice: %q", errb.String())
	}

	if ok, err := autoApplyForTUI(p, p.K9sDir()); !ok || err != nil {
		t.Fatalf("auto-apply: %v %v", ok, err)
	}
	errb.Reset()
	ov := filepath.Join(p.OverridesK9sDir(), "hotkeys.yaml")
	testenv.WriteFile(t, ov, "hotKeys: {}\n")
	future := time.Now().Add(time.Minute)
	if err := os.Chtimes(ov, future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := autoApplyForTUI(p, p.K9sDir()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errb.String(), "개인 오버라이드가 마지막 apply 이후 바뀌었습니다: ") || !strings.Contains(errb.String(), "'dkctl config apply'") {
		t.Errorf("no overrides notice: %q", errb.String())
	}
}

// TestConfigStatusUnreadableCurrent checks that config status reports an
// installed standard it cannot parse instead of "clusters: 0".
func TestConfigStatusUnreadableCurrent(t *testing.T) {
	p, _ := stdSyncedHome(t)
	testenv.WriteFile(t, filepath.Join(p.StandardCurrent(), "clusters.yaml"), "clusters: [{name: a, regoin: x}]\n")
	out, _, code := run(t, "config", "status")
	want := `clusters:    확인 불가 - 설치된 표준 설정을 읽을 수 없습니다: clusters.yaml: YAML 파싱 실패: 1번째 줄: clusters[0](a): 알 수 없는 키 "regoin" (비슷한 키: region) ('dkctl config sync'로 다시 동기화하세요)`
	if code != 0 || !strings.Contains(out, want) || strings.Contains(out, "clusters:    0") {
		t.Errorf("status: %d\n%s", code, out)
	}
}

// TestSymlinkedStandardLockReportedOnce checks that a standard/.lock that
// is a symbolic link is reported once per process: `config apply` prints
// it as its error only (not also as a recovery warning), and commands
// that do not take the lock do not warn on every run.
func TestSymlinkedStandardLockReportedOnce(t *testing.T) {
	p, _ := stdSyncedHome(t)
	target := filepath.Join(t.TempDir(), "outside-lock")
	if err := os.Remove(p.StandardLock()); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.StandardLock()); err != nil {
		t.Skipf("symlink: %v", err)
	}
	text := "잠금 파일이 일반 파일이 아닙니다"
	var out, errb bytes.Buffer
	code := execute(&App{Out: &out, ErrOut: &errb, In: strings.NewReader("")}, []string{"config", "apply"})
	if code == 0 || strings.Count(errb.String(), text) != 1 || !strings.Contains(errb.String(), "오류: 표준 설정 잠금 실패: ") || strings.Contains(errb.String(), "복구 실패") {
		t.Errorf("apply: %d\n%s", code, errb.String())
	}
	for _, args := range [][]string{{"config", "status"}, {"clusters"}} {
		out.Reset()
		errb.Reset()
		code := execute(&App{Out: &out, ErrOut: &errb, In: strings.NewReader("")}, args)
		if code != 0 || strings.Contains(errb.String(), text) {
			t.Errorf("%q: %d\n%s", args, code, errb.String())
		}
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("symlink target touched: %v", err)
	}
}
