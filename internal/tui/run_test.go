// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package tui

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/k9scfg"
	"github.com/ideyedi/dkctl/internal/logx"
	"github.com/ideyedi/dkctl/internal/shim"
)

// runEnv isolates everything Run touches: the user and dkctl homes, the
// process environment it sets, the terminal check and k9s itself.
type runEnv struct {
	p        home.Paths
	userHome string
	stdout   bytes.Buffer
	stderr   bytes.Buffer
	// k9sArgs is set when k9s was started.
	k9sArgs   []string
	k9sCalled bool
	k9sErr    error
	// envAtStart captures environment variables when k9s starts.
	envAtStart map[string]string
	// k9sRun, if set, runs as k9s.
	k9sRun func()
}

func newRunEnv(t *testing.T) *runEnv {
	t.Helper()
	e := &runEnv{userHome: t.TempDir()}
	e.p = home.Paths{Root: filepath.Join(e.userHome, ".dkctl")}
	for _, k := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(k, e.userHome)
	}
	for _, k := range []string{"HOMEDRIVE", "HOMEPATH", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME",
		"KUBECONFIG", "KUBECACHEDIR", "K9S_CONFIG_DIR", "K9S_LOGS_DIR", EnvNonInteractive, EnvExecLog, "DKCTL_KUBECONFIG_MODE"} {
		t.Setenv(k, "")
	}
	t.Setenv("PATH", os.Getenv("PATH"))
	// tcell needs a cursor-addressable TERM; the developer's may be dumb.
	t.Setenv("TERM", "xterm-256color")
	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", filepath.Join(e.userHome, "AppData", "Local"))
		t.Setenv("APPDATA", filepath.Join(e.userHome, "AppData", "Roaming"))
	}

	exe := filepath.Join(t.TempDir(), "dkctl")
	if err := os.WriteFile(exe, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldExe, oldTTY, oldExec, oldLog, oldTerm := shim.ExecutableFunc, openTTY, executeK9s, setupLogging, stderrIsTerminal
	oldGuard, oldUmask := installGuard, setPrivateUmask
	t.Cleanup(func() {
		shim.ExecutableFunc, openTTY, executeK9s, setupLogging, stderrIsTerminal = oldExe, oldTTY, oldExec, oldLog, oldTerm
		installGuard, setPrivateUmask = oldGuard, oldUmask
	})
	shim.ExecutableFunc = func() (string, error) { return exe, nil }
	openTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	setupLogging = func([]string) error { return nil }
	stderrIsTerminal = func() bool { return false }
	executeK9s = func(use string, args []string) error {
		e.k9sCalled, e.k9sArgs = true, args
		e.envAtStart = map[string]string{}
		for _, k := range []string{"K9S_CONFIG_DIR", "K9S_LOGS_DIR", "KUBECACHEDIR", EnvNonInteractive, EnvExecLog} {
			e.envAtStart[k] = os.Getenv(k)
		}
		if e.k9sRun != nil {
			e.k9sRun()
		}
		return e.k9sErr
	}
	return e
}

func (e *runEnv) run(h Hooks, args ...string) int {
	h.Stdout, h.Stderr = &e.stdout, &e.stderr
	return Run(e.p, args, h)
}

// Spec 5.1/6.3: every argument goes to k9s; completion only skips the
// cluster steps (no terminal, context or token needed).
func TestRunCompletionGoesToK9s(t *testing.T) {
	e := newRunEnv(t)
	openTTY = func() (*os.File, error) { return nil, errors.New("no tty") }
	h := Hooks{EffectiveContext: func(home.Paths, []string) (string, bool, bool, error) {
		t.Fatal("completion must not resolve the context")
		return "", false, false, nil
	}}
	if code := e.run(h, "completion", "zsh"); code != 0 {
		t.Fatalf("code %d stderr %q", code, e.stderr.String())
	}
	if !e.k9sCalled || strings.Join(e.k9sArgs, " ") != "completion zsh" {
		t.Fatalf("k9s called %v with %q", e.k9sCalled, e.k9sArgs)
	}
	if e.stderr.Len() != 0 {
		t.Fatalf("stderr %q", e.stderr.String())
	}
}

func TestRunHelpPrintsDkctlFlags(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		e := newRunEnv(t)
		if code := e.run(Hooks{}, args...); code != 0 {
			t.Fatalf("%q: code %d", args, code)
		}
		if !strings.HasPrefix(e.stdout.String(), HelpText) || !strings.Contains(HelpText, FlagK9sDir) || !strings.Contains(HelpText, "dkctl help tui") {
			t.Fatalf("%q: stdout %q", args, e.stdout.String())
		}
		if !e.k9sCalled {
			t.Fatalf("%q: k9s help not shown", args)
		}
	}
}

func TestRunWithoutTerminalFailsEarly(t *testing.T) {
	e := newRunEnv(t)
	openTTY = func() (*os.File, error) { return nil, errors.New("device not configured") }
	applied := false
	code := e.run(Hooks{AutoApply: func(home.Paths, string) (bool, error) { applied = true; return true, nil }}, "-c", "pods")
	if code != 1 || e.k9sCalled || applied {
		t.Fatalf("code %d k9s %v applied %v", code, e.k9sCalled, applied)
	}
	if got := e.stderr.String(); got != "오류: dkctl tui는 터미널(TTY)에서 실행해야 합니다\n" {
		t.Fatalf("stderr %q", got)
	}
}

// Spec 6.3 step 2 holds for info/version/help too: the standard is applied
// before the forced config.yaml creates the k9s directory (otherwise a
// later TUI start would find the directory and never apply). The cluster
// steps are skipped and an unsynced home prints no sync notice.
func TestRunInfoAppliesWithoutCluster(t *testing.T) {
	for _, args := range [][]string{{"info"}, {"version"}, {"help"}, {"--help"}} {
		e := newRunEnv(t)
		openTTY = func() (*os.File, error) { return nil, errors.New("no tty") }
		applied := false
		h := Hooks{
			AutoApply: func(_ home.Paths, k9sDir string) (bool, error) {
				applied = true
				if _, err := os.Stat(k9sDir); !os.IsNotExist(err) {
					t.Errorf("%q: k9s dir exists before the auto-apply: %v", args, err)
				}
				return false, nil
			},
			EffectiveContext: func(home.Paths, []string) (string, bool, bool, error) {
				t.Fatal("info must not resolve the context")
				return "", false, false, nil
			},
		}
		if code := e.run(h, args...); code != 0 {
			t.Fatalf("%q: code %d stderr %q", args, code, e.stderr.String())
		}
		if !applied {
			t.Fatalf("%q: auto-apply skipped", args)
		}
		if e.stderr.Len() != 0 {
			t.Fatalf("%q: stderr %q", args, e.stderr.String())
		}
		// Spec 5.4/6.3 step 3: the shim is made on every start.
		if _, err := os.Lstat(e.p.ShimPath()); err != nil {
			t.Errorf("%q: no kubectl shim: %v", args, err)
		}
		// info still reports the dkctl paths.
		if e.envAtStart["K9S_CONFIG_DIR"] != e.p.K9sDir() || e.envAtStart["K9S_LOGS_DIR"] != e.p.LogsK9sDir() {
			t.Fatalf("%q: env %v", args, e.envAtStart)
		}
	}
}

// The auto-apply hook's notices (lock wait, command path) reach stderr for
// info, and a synced home prints no sync notice.
func TestRunInfoKeepsHookNotices(t *testing.T) {
	e := newRunEnv(t)
	h := Hooks{AutoApply: func(home.Paths, string) (bool, error) {
		fmt.Fprintln(&e.stderr, "hook notice")
		return true, nil
	}}
	if code := e.run(h, "info"); code != 0 {
		t.Fatalf("code %d", code)
	}
	if e.stderr.String() != "hook notice\n" {
		t.Fatalf("stderr %q", e.stderr.String())
	}
}

func TestRunAutoApplyErrorStopsInfo(t *testing.T) {
	e := newRunEnv(t)
	h := Hooks{AutoApply: func(home.Paths, string) (bool, error) { return true, errors.New("locked") }}
	if code := e.run(h, "info"); code != 1 || e.k9sCalled {
		t.Fatalf("code %d k9s %v", code, e.k9sCalled)
	}
	if e.stderr.String() != "오류: k9s 설정을 적용하지 못했습니다: locked\n" {
		t.Fatalf("stderr %q", e.stderr.String())
	}
}

func TestRunUnsyncedNoticeForTUI(t *testing.T) {
	e := newRunEnv(t)
	h := Hooks{AutoApply: func(home.Paths, string) (bool, error) { return false, nil }}
	if code := e.run(h, "-c", "pods"); code != 0 {
		t.Fatalf("code %d", code)
	}
	if e.stderr.String() != "표준 설정이 아직 동기화되지 않았습니다. 'dkctl config sync'를 실행하세요.\n" {
		t.Fatalf("stderr %q", e.stderr.String())
	}
}

// The terminal guard and the private umask wrap the k9s run.
func TestRunInstallsGuardAroundK9s(t *testing.T) {
	e := newRunEnv(t)
	ttyFile, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ttyFile.Close() })
	openTTY = func() (*os.File, error) { return ttyFile, nil }
	var events []string
	installGuard = func(tty *os.File, cleanup func()) func() {
		if tty != ttyFile {
			t.Errorf("guard got %v, want the opened terminal", tty)
		}
		if cleanup == nil {
			t.Error("guard without cleanup")
		}
		events = append(events, "guard")
		return func() { events = append(events, "release") }
	}
	setPrivateUmask = func() func() {
		events = append(events, "umask")
		return func() { events = append(events, "restore umask") }
	}
	e.k9sRun = func() { events = append(events, "k9s") }
	if code := e.run(Hooks{}, "-c", "pods"); code != 0 {
		t.Fatalf("code %d: %s", code, e.stderr.String())
	}
	if got, want := strings.Join(events, ","), "umask,guard,k9s,release,restore umask"; got != want {
		t.Fatalf("events %s, want %s", got, want)
	}

	// info has no terminal: the guard gets nil and does nothing.
	events = nil
	installGuard = func(tty *os.File, _ func()) func() {
		if tty != nil {
			t.Errorf("info: guard got %v", tty)
		}
		events = append(events, "guard")
		return func() {}
	}
	if code := e.run(Hooks{}, "info"); code != 0 || len(events) == 0 {
		t.Fatalf("info: code %d events %v", code, events)
	}
}

func TestRunSetsExecLogAndPrivateDirs(t *testing.T) {
	e := newRunEnv(t)
	if code := e.run(Hooks{}, "-c", "pods"); code != 0 {
		t.Fatalf("code %d: %s", code, e.stderr.String())
	}
	if got, want := e.envAtStart[EnvExecLog], filepath.Join(e.p.LogsK9sDir(), ExecLogFile); got != want {
		t.Errorf("%s = %q, want %q", EnvExecLog, got, want)
	}
	if e.envAtStart[EnvNonInteractive] != "1" {
		t.Errorf("%s not set", EnvNonInteractive)
	}
	if e.envAtStart["KUBECACHEDIR"] != e.p.KubeCacheDir() {
		t.Errorf("KUBECACHEDIR = %q", e.envAtStart["KUBECACHEDIR"])
	}
	dirs := []string{e.p.CacheDir(), e.p.KubeCacheDir()}
	for _, d := range k9sRuntimeDirs {
		dirs = append(dirs, filepath.Join(e.p.K9sDir(), d))
	}
	for _, d := range dirs {
		st, err := os.Stat(d)
		if err != nil {
			t.Errorf("%s: %v", d, err)
			continue
		}
		if runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
			t.Errorf("%s mode %o, want 700", d, st.Mode().Perm())
		}
	}
}

func TestRunMissingContext(t *testing.T) {
	e := newRunEnv(t)
	h := Hooks{
		EffectiveContext: func(_ home.Paths, args []string) (string, bool, bool, error) {
			return ContextArg(args), false, false, nil
		},
		LookupContext: func(_ home.Paths, _ []string, name string) (string, error) {
			return "", &ContextNotFoundError{Name: name, Available: []string{"a-ro", "a-rw"}}
		},
	}
	if code := e.run(h, "--context", "nope"); code != 1 || e.k9sCalled {
		t.Fatalf("code %d k9s %v", code, e.k9sCalled)
	}
	want := "오류: kubeconfig에 없는 컨텍스트입니다: \"nope\". 사용 가능: a-ro, a-rw\n"
	if !strings.HasSuffix(e.stderr.String(), want) {
		t.Fatalf("stderr %q", e.stderr.String())
	}
}

func TestRunAuthRejected(t *testing.T) {
	e := newRunEnv(t)
	preAuthed := false
	h := Hooks{
		EffectiveContext: func(home.Paths, []string) (string, bool, bool, error) { return "a-ro", true, false, nil },
		LookupContext:    func(home.Paths, []string, string) (string, error) { return "https://127.0.0.1:1", nil },
		PreAuth:          func(home.Paths, []string, string) error { preAuthed = true; return nil },
		ProbeAuth:        func(home.Paths, []string, string) int { return 401 },
	}
	if code := e.run(h); code != 1 || e.k9sCalled || !preAuthed {
		t.Fatalf("code %d k9s %v preAuth %v", code, e.k9sCalled, preAuthed)
	}
	for _, want := range []string{"클러스터가 인증을 거부했습니다(401)", "다음 명령의 결과를 확인하세요: dkctl auth whoami --context a-ro\n",
		"access entry(https://github.com/ideyedi/dkctl/blob/main/docs/eks-prerequisites.md)"} {
		if !strings.Contains(e.stderr.String(), want) {
			t.Errorf("stderr lacks %q: %q", want, e.stderr.String())
		}
	}
}

func TestRunProbeOnlyForDkctlContexts(t *testing.T) {
	e := newRunEnv(t)
	h := Hooks{
		EffectiveContext: func(home.Paths, []string) (string, bool, bool, error) { return "kind-x", false, false, nil },
		ProbeAuth: func(home.Paths, []string, string) int {
			t.Fatal("probe for a user context")
			return 0
		},
	}
	if code := e.run(h); code != 0 || !e.k9sCalled {
		t.Fatalf("code %d", code)
	}
}

func TestRunConnectingLine(t *testing.T) {
	e := newRunEnv(t)
	stderrIsTerminal = func() bool { return true }
	h := Hooks{
		EffectiveContext: func(home.Paths, []string) (string, bool, bool, error) { return "a-rw", true, true, nil },
		LookupContext:    func(home.Paths, []string, string) (string, error) { return "https://example.invalid", nil },
		ProbeAuth:        func(home.Paths, []string, string) int { return 0 },
	}
	if code := e.run(h); code != 0 {
		t.Fatalf("code %d", code)
	}
	want := "[rw] a-rw\n클러스터에 연결 중: a-rw (https://example.invalid)…\n"
	if !strings.HasSuffix(e.stderr.String(), want) {
		t.Fatalf("stderr %q", e.stderr.String())
	}
}

func TestRunK9sErrorIsOneLine(t *testing.T) {
	e := newRunEnv(t)
	e.k9sErr = errors.New("exit status 1")
	h := Hooks{EffectiveContext: func(home.Paths, []string) (string, bool, bool, error) { return "a-ro", true, false, nil }}
	if code := e.run(h); code != 1 {
		t.Fatalf("code %d", code)
	}
	lines := strings.Split(strings.TrimSuffix(e.stderr.String(), "\n"), "\n")
	last := lines[len(lines)-1]
	for _, want := range []string{"오류: k9s가 오류로 종료되었습니다(exit status 1)", filepath.Join(e.p.LogsK9sDir(), "k9s.log"),
		filepath.Join(e.p.LogsK9sDir(), ExecLogFile), "dkctl auth whoami --context a-ro"} {
		if !strings.Contains(last, want) {
			t.Errorf("last line lacks %q: %q", want, last)
		}
	}
}

func TestRunRefusesK9sDefaultDir(t *testing.T) {
	e := newRunEnv(t)
	def := k9sDefaultDirs()[0]
	if err := os.MkdirAll(def, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(def, "config.yaml"), []byte("# mine\nk9s: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{def, filepath.Join(def, "sub")} {
		e.stderr.Reset()
		if code := e.run(Hooks{}, FlagK9sDir+"="+v, "info"); code != 1 || e.k9sCalled {
			t.Fatalf("%s: code %d", v, code)
		}
		if !strings.Contains(e.stderr.String(), "k9s 기본 설정 디렉터리") {
			t.Fatalf("stderr %q", e.stderr.String())
		}
	}
	bb, _ := os.ReadFile(filepath.Join(def, "config.yaml"))
	if string(bb) != "# mine\nk9s: {}\n" {
		t.Fatalf("user k9s config rewritten: %q", bb)
	}
}

func TestRunExpandsTildeInK9sDir(t *testing.T) {
	e := newRunEnv(t)
	cwd := t.TempDir()
	t.Chdir(cwd)
	if code := e.run(Hooks{}, FlagK9sDir+"=~/myk9s", "info"); code != 0 {
		t.Fatalf("code %d: %s", code, e.stderr.String())
	}
	want := filepath.Join(e.userHome, "myk9s")
	if e.envAtStart["K9S_CONFIG_DIR"] != want {
		t.Fatalf("K9S_CONFIG_DIR = %q, want %q", e.envAtStart["K9S_CONFIG_DIR"], want)
	}
	if _, err := os.Stat(filepath.Join(cwd, "~")); err == nil {
		t.Fatal("literal ~ directory created")
	}
}

func TestRunWarnsOnUnmanagedK9sDir(t *testing.T) {
	e := newRunEnv(t)
	dir := filepath.Join(t.TempDir(), "personal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("k9s:\n  refreshRate: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := e.run(Hooks{}, FlagK9sDir, dir, "info"); code != 0 {
		t.Fatalf("code %d", code)
	}
	if !strings.Contains(e.stderr.String(), "경고: dkctl이 관리하던 k9s 설정 디렉터리가 아닙니다: "+dir) {
		t.Fatalf("stderr %q", e.stderr.String())
	}
	// The second run sees the forced keys dkctl wrote and stays quiet.
	e.stderr.Reset()
	if code := e.run(Hooks{}, FlagK9sDir, dir, "info"); code != 0 || e.stderr.Len() != 0 {
		t.Fatalf("code %d stderr %q", code, e.stderr.String())
	}
}

func TestExpandHome(t *testing.T) {
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("USERPROFILE", uh)
	cases := map[string]string{
		"~":       uh,
		"~/a/b":   filepath.Join(uh, "a", "b"),
		"/abs":    "/abs",
		"rel":     "rel",
		"~other":  "~other",
		"a/~/b":   "a/~/b",
		"~/":      uh,
		"~/../.x": filepath.Join(uh, "..", ".x"),
	}
	if runtime.GOOS == "windows" {
		cases[`~\w`] = filepath.Join(uh, "w")
	}
	for in, want := range cases {
		got, err := expandHome(in)
		if err != nil || got != want {
			t.Errorf("expandHome(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestUnmanagedK9sDir(t *testing.T) {
	dir := t.TempDir()
	if unmanagedK9sDir(dir) {
		t.Error("empty dir")
	}
	if unmanagedK9sDir(filepath.Join(dir, "missing")) {
		t.Error("missing dir")
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !unmanagedK9sDir(dir) {
		t.Error("non-empty dir without config.yaml")
	}
	if err := k9scfg.EnsureForcedConfig(dir); err != nil {
		t.Fatal(err)
	}
	if unmanagedK9sDir(dir) {
		t.Error("dir with forced keys")
	}
}

func TestContextNotFoundErrorWithKubeconfig(t *testing.T) {
	err := &ContextNotFoundError{Name: "nope", Kubeconfig: "/tmp/kc.yaml"}
	got := err.Error()
	if want := `--kubeconfig 파일에 없는 컨텍스트입니다: "nope" (파일: /tmp/kc.yaml). 사용 가능: 없음`; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if strings.Contains(got, "dkctl use") {
		t.Fatalf("suggests 'dkctl use' for a --kubeconfig file: %q", got)
	}
	// No contexts at all (before the first sync): 'dkctl use' cannot make
	// one, 'dkctl config sync' does.
	got = (&ContextNotFoundError{Name: "nope"}).Error()
	if want := `kubeconfig에 없는 컨텍스트입니다: "nope". 사용할 수 있는 컨텍스트가 아직 없습니다. 'dkctl config sync'를 실행하세요`; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRunDebugLogRedactsToken(t *testing.T) {
	e := newRunEnv(t)
	var logs bytes.Buffer
	if err := logx.SetLevel("debug"); err != nil {
		t.Fatal(err)
	}
	logx.SetOutput(&logs)
	t.Cleanup(func() {
		_ = logx.SetLevel("warn")
		logx.SetOutput(os.Stderr)
	})
	if code := e.run(Hooks{}, "--token", "SECRET-BEARER-1", "--token=SECRET-BEARER-2", "--password", "SECRET-PW", "-c", "pods"); code != 0 {
		t.Fatalf("code %d: %s", code, e.stderr.String())
	}
	out := logs.String()
	if !strings.Contains(out, "starting k9s") {
		t.Fatalf("no debug line: %q", out)
	}
	for _, secret := range []string{"SECRET-BEARER-1", "SECRET-BEARER-2", "SECRET-PW"} {
		if strings.Contains(out, secret) || strings.Contains(e.stderr.String(), secret) {
			t.Errorf("log contains %s: %q", secret, out)
		}
	}
	// k9s itself still gets the real values.
	if strings.Join(e.k9sArgs, " ") != "--token SECRET-BEARER-1 --token=SECRET-BEARER-2 --password SECRET-PW -c pods" {
		t.Fatalf("k9s args %q", e.k9sArgs)
	}
}

func TestRunRefusesUserK9sConfigDir(t *testing.T) {
	e := newRunEnv(t)
	mine := filepath.Join(t.TempDir(), "my-k9s")
	if err := os.MkdirAll(mine, 0o700); err != nil {
		t.Fatal(err)
	}
	const cfg = "# mine\nk9s: {}\n"
	if err := os.WriteFile(filepath.Join(mine, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{mine, filepath.Join(mine, "sub")} {
		t.Setenv("K9S_CONFIG_DIR", mine)
		t.Setenv("K9S_LOGS_DIR", "")
		e.stderr.Reset()
		if code := e.run(Hooks{}, FlagK9sDir, v, "info"); code != 1 || e.k9sCalled {
			t.Fatalf("%s: code %d k9s %v", v, code, e.k9sCalled)
		}
		if !strings.Contains(e.stderr.String(), "K9S_CONFIG_DIR에 설정된 개인 k9s 설정 디렉터리는 쓸 수 없습니다: "+mine) {
			t.Fatalf("stderr %q", e.stderr.String())
		}
	}
	bb, _ := os.ReadFile(filepath.Join(mine, "config.yaml"))
	if string(bb) != cfg {
		t.Fatalf("user k9s config rewritten: %q", bb)
	}
	if ents, _ := os.ReadDir(mine); len(ents) != 1 {
		t.Fatalf("dkctl wrote into the user's k9s dir: %v", ents)
	}

	// A shell started from k9s inherits K9S_CONFIG_DIR together with
	// dkctl's K9S_LOGS_DIR: that directory is dkctl's, not the user's.
	other := filepath.Join(t.TempDir(), "dk-k9s")
	t.Setenv("K9S_CONFIG_DIR", other)
	t.Setenv("K9S_LOGS_DIR", e.p.LogsK9sDir())
	e.stderr.Reset()
	if code := e.run(Hooks{}, FlagK9sDir, other, "info"); code != 0 || !e.k9sCalled {
		t.Fatalf("nested run: code %d stderr %q", code, e.stderr.String())
	}
}

func TestRunRefusesBroadK9sDir(t *testing.T) {
	e := newRunEnv(t)
	for _, v := range []string{"~", e.userHome, e.p.Root, filepath.Dir(e.userHome), filepath.Join(e.userHome, ".config")} {
		e.stderr.Reset()
		if code := e.run(Hooks{}, FlagK9sDir, v, "version"); code != 1 || e.k9sCalled {
			t.Fatalf("%s: code %d k9s %v", v, code, e.k9sCalled)
		}
		if !strings.Contains(e.stderr.String(), "값으로 쓸 수 없는 디렉터리입니다") && !strings.Contains(e.stderr.String(), "k9s 기본 설정 디렉터리") {
			t.Fatalf("%s: stderr %q", v, e.stderr.String())
		}
	}
	if _, err := os.Stat(filepath.Join(e.userHome, "config.yaml")); err == nil {
		t.Fatal("config.yaml written into the user home")
	}
	// A new directory below the home is fine.
	if code := e.run(Hooks{}, FlagK9sDir, filepath.Join(e.userHome, "k9s-alt"), "version"); code != 0 {
		t.Fatalf("code %d: %s", code, e.stderr.String())
	}
}

// The data, state and cache roots that k9s and other programs share, and
// the parents of every k9s default directory, are refused like the home.
func TestResolveK9sDirRefusesDataRoots(t *testing.T) {
	e := newRunEnv(t)
	uh := e.userHome
	xdg := filepath.Join(t.TempDir(), "xdg")
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(xdg, "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(xdg, "cache"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(xdg, "config"))
	win := filepath.Join(t.TempDir(), "win")
	t.Setenv("APPDATA", filepath.Join(win, "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(win, "Local"))
	refused := []string{
		filepath.Join(uh, "Library", "Application Support"),
		filepath.Join(uh, "Library", "Caches"),
		filepath.Join(uh, "Library"),
		filepath.Join(uh, ".local", "share"),
		filepath.Join(uh, ".local", "state"),
		filepath.Join(uh, ".local"),
		filepath.Join(uh, ".cache"),
		"~/.cache",
		filepath.Join(xdg, "data"),
		filepath.Join(xdg, "state"),
		filepath.Join(xdg, "cache"),
		filepath.Join(xdg, "config"),
		xdg,
		filepath.Join(win, "Roaming"),
		filepath.Join(win, "Local"),
		win,
	}
	for _, v := range refused {
		_, err := ResolveK9sDir(e.p, "--k9s-dir", v)
		if err == nil || !strings.Contains(err.Error(), "--k9s-dir 값으로 쓸 수 없는 디렉터리입니다") {
			t.Errorf("%s: got %v, want refused as a broad directory", v, err)
		}
	}
	// A new tool directory below those roots is fine (only the roots and
	// their parents are refused).
	for _, v := range []string{
		filepath.Join(uh, ".local", "share", "k9s-alt"),
		filepath.Join(uh, "Library", "Application Support", "k9s-alt"),
		filepath.Join(xdg, "data", "k9s-alt"),
	} {
		if _, err := ResolveK9sDir(e.p, "--k9s-dir", v); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	// The same rule for dkctl tui.
	if code := e.run(Hooks{}, FlagK9sDir, filepath.Join(uh, ".local", "share"), "version"); code != 1 || e.k9sCalled {
		t.Fatalf("tui: code %d k9s %v", code, e.k9sCalled)
	}
	if _, err := os.Stat(filepath.Join(uh, ".local", "share", "config.yaml")); err == nil {
		t.Fatal("config.yaml written into ~/.local/share")
	}
}

func TestRunTightensKubeCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	e := newRunEnv(t)
	// Left over from an earlier run that a signal ended.
	stale := filepath.Join(e.p.KubeCacheDir(), "http", "stale")
	if err := os.MkdirAll(filepath.Dir(stale), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stale, 0o660); err != nil {
		t.Fatal(err)
	}
	var fresh, dir string
	var staleAtStart os.FileMode
	e.k9sRun = func() {
		st, _ := os.Stat(stale)
		staleAtStart = st.Mode().Perm()
		// What client-go's diskv and discovery cache do.
		dir = filepath.Join(e.p.KubeCacheDir(), "discovery", "127.0.0.1_6443")
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Error(err)
		}
		_ = os.Chmod(dir, 0o750)
		fresh = filepath.Join(dir, "servergroups.json")
		if err := os.WriteFile(fresh, []byte("{}"), 0o660); err != nil {
			t.Error(err)
		}
		_ = os.Chmod(fresh, 0o660)
	}
	if code := e.run(Hooks{}, "-c", "pods"); code != 0 {
		t.Fatalf("code %d: %s", code, e.stderr.String())
	}
	if staleAtStart != 0o600 {
		t.Errorf("stale cache file mode %o before k9s, want 600", staleAtStart)
	}
	for path, want := range map[string]os.FileMode{fresh: 0o600, dir: 0o700, stale: 0o600} {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s mode %o, want %o", path, st.Mode().Perm(), want)
		}
	}
}

// writeMode creates path (and its parent) and forces mode, as client-go's
// disk cache does with an explicit chmod.
func writeMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestRunTightensKubeCacheWithoutCluster(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	e := newRunEnv(t)
	// Left by an earlier run that k9s ended with os.Exit (a normal quit).
	group := filepath.Join(e.p.KubeCacheDir(), "http", "group")
	exec := filepath.Join(e.p.KubeCacheDir(), "http", "exec")
	writeMode(t, group, 0o660)
	writeMode(t, exec, 0o700)
	var atStart os.FileMode
	e.k9sRun = func() {
		st, _ := os.Stat(group)
		atStart = st.Mode().Perm()
	}
	if code := e.run(Hooks{}, "info"); code != 0 || !e.k9sCalled {
		t.Fatalf("code %d: %s", code, e.stderr.String())
	}
	if atStart != 0o600 {
		t.Errorf("cache file mode %o when k9s started, want 600", atStart)
	}
	// fsutil.TightenTree rules: no group/other bits and no owner execute bit.
	for _, path := range []string{group, exec} {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %o, want 600", path, st.Mode().Perm())
		}
	}
}

func TestRunTightensKubeCacheWhileK9sRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	e := newRunEnv(t)
	oldFirst, old := kubeCacheTightenFirst, kubeCacheTightenInterval
	kubeCacheTightenFirst, kubeCacheTightenInterval = 10*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { kubeCacheTightenFirst, kubeCacheTightenInterval = oldFirst, old })
	fresh := filepath.Join(e.p.KubeCacheDir(), "discovery", "x", "servergroups.json")
	var during os.FileMode
	e.k9sRun = func() {
		// k9s writes a 0660 file and keeps running; a normal quit would
		// os.Exit, so only tightening during the run can fix it.
		writeMode(t, fresh, 0o660)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if st, err := os.Stat(fresh); err == nil && st.Mode().Perm() == 0o600 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		st, _ := os.Stat(fresh)
		during = st.Mode().Perm()
	}
	if code := e.run(Hooks{}, "-c", "pods"); code != 0 {
		t.Fatalf("code %d: %s", code, e.stderr.String())
	}
	if during != 0o600 {
		t.Errorf("cache file mode %o while k9s ran, want 600", during)
	}
}

func TestTightenPeriodicallyStops(t *testing.T) {
	var mu sync.Mutex
	n := 0
	stop := tightenPeriodically(func() { mu.Lock(); n++; mu.Unlock() }, time.Millisecond, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	stop()
	stop() // idempotent
	mu.Lock()
	after := n
	mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if after == 0 || n != after {
		t.Fatalf("ran %d times before stop, %d after", after, n)
	}
	if s := tightenPeriodically(func() { t.Error("ran with interval 0") }, 0, 0); s != nil {
		s()
	}
}

// The first tightening comes soon after k9s starts, not one full interval
// later: a short session quits with os.Exit before the second tick.
func TestTightenPeriodicallyFirstTickEarly(t *testing.T) {
	ran := make(chan struct{}, 10)
	stop := tightenPeriodically(func() { ran <- struct{}{} }, 5*time.Millisecond, time.Hour)
	defer stop()
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("first tightening did not run before the interval")
	}
	select {
	case <-ran:
		t.Fatal("ran again before the interval")
	case <-time.After(30 * time.Millisecond):
	}
}

func TestKubeCacheTightenFirstIsEarly(t *testing.T) {
	if kubeCacheTightenFirst < time.Second || kubeCacheTightenFirst > 3*time.Second {
		t.Errorf("first tightening after %v, want 1-3s", kubeCacheTightenFirst)
	}
	if kubeCacheTightenInterval != 15*time.Second {
		t.Errorf("interval %v, want 15s", kubeCacheTightenInterval)
	}
}

func TestRunRefusesDkctlHomeEntries(t *testing.T) {
	e := newRunEnv(t)
	// The checker's repro: a personal override config with a comment.
	overrides := e.p.OverridesK9sDir()
	const cfg = "# personal\nk9s:\n  ui: {skin: x}\n"
	writeMode(t, filepath.Join(overrides, "config.yaml"), 0o600)
	if err := os.WriteFile(filepath.Join(overrides, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	unmanaged := filepath.Join(e.p.Root, "notes")
	writeMode(t, filepath.Join(unmanaged, "todo.txt"), 0o600)
	refused := []string{
		overrides, filepath.Join(e.p.Root, "overrides"),
		e.p.StandardDir(), e.p.StandardCurrent(),
		e.p.CacheDir(), e.p.KubeCacheDir(), filepath.Join(e.p.CacheDir(), "k9s-new"),
		e.p.LogsK9sDir(), filepath.Join(e.p.Root, "logs"),
		e.p.BinDir(), e.p.Kubeconfig(), e.p.Kubeconfig() + ".lock", e.p.UserConfig(),
		filepath.Join(e.p.K9sDir(), "skins"), filepath.Join(e.p.K9sDir(), "alt"),
		unmanaged,
	}
	for _, v := range refused {
		e.stderr.Reset()
		e.k9sCalled = false
		if code := e.run(Hooks{}, FlagK9sDir, v, "info"); code != 1 || e.k9sCalled {
			t.Fatalf("%s: code %d k9s %v", v, code, e.k9sCalled)
		}
		if !strings.Contains(e.stderr.String(), FlagK9sDir+" 값으로 쓸 수 없는 디렉터리입니다: "+v) {
			t.Fatalf("%s: stderr %q", v, e.stderr.String())
		}
	}
	if bb, _ := os.ReadFile(filepath.Join(overrides, "config.yaml")); string(bb) != cfg {
		t.Fatalf("override config rewritten: %q", bb)
	}
	if ents, _ := os.ReadDir(overrides); len(ents) != 1 {
		t.Fatalf("dkctl wrote into the overrides dir: %v", ents)
	}

	// Allowed: the default k9s dir, a new or empty dir, a managed dir.
	empty := filepath.Join(e.p.Root, "k9s-empty")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	managed := filepath.Join(e.p.Root, "k9s-managed")
	writeMode(t, filepath.Join(managed, k9scfg.ManifestFile), 0o600)
	for _, v := range []string{e.p.K9sDir(), filepath.Join(e.p.Root, "k9s-new"), empty, managed} {
		e.stderr.Reset()
		if code := e.run(Hooks{}, FlagK9sDir, v, "info"); code != 0 {
			t.Fatalf("%s: code %d: %s", v, code, e.stderr.String())
		}
	}
}

func TestResolveK9sDirExported(t *testing.T) {
	e := newRunEnv(t)
	mine := filepath.Join(t.TempDir(), "my-k9s")
	t.Setenv("K9S_CONFIG_DIR", mine)
	_, err := ResolveK9sDir(e.p, "--k9s-dir", filepath.Join(mine, "x"))
	if err == nil || !strings.HasPrefix(err.Error(), "--k9s-dir 값으로 K9S_CONFIG_DIR에 설정된") {
		t.Fatalf("got %v", err)
	}
	got, err := ResolveK9sDir(e.p, "--k9s-dir", "~/k9s-alt")
	if err != nil || got != filepath.Join(e.userHome, "k9s-alt") {
		t.Fatalf("got %q, %v", got, err)
	}
	if w := UnmanagedK9sDirWarning(got); w != "" {
		t.Fatalf("warning for a missing dir: %q", w)
	}
}

func TestRunMissingKubeconfig(t *testing.T) {
	e := newRunEnv(t)
	looked := ""
	h := Hooks{
		// No current-context: the file is missing.
		EffectiveContext: func(home.Paths, []string) (string, bool, bool, error) { return "", false, false, nil },
		LookupContext: func(_ home.Paths, _ []string, name string) (string, error) {
			looked = "called"
			return "", &KubeconfigNotFoundError{Path: "/nope/kc"}
		},
	}
	if code := e.run(h, "--kubeconfig", "/nope/kc"); code != 1 || e.k9sCalled || looked == "" {
		t.Fatalf("code %d k9s %v looked %q", code, e.k9sCalled, looked)
	}
	if want := "오류: --kubeconfig 파일이 없습니다: /nope/kc. 경로를 확인하세요\n"; !strings.HasSuffix(e.stderr.String(), want) {
		t.Fatalf("stderr %q", e.stderr.String())
	}
}
