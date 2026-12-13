// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/tui"
)

// tuiKubeconfig writes a kubeconfig with contexts a and b; a points at
// server and authenticates with a static token.
func tuiKubeconfig(t *testing.T, server string) (home.Paths, string) {
	t.Helper()
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("USERPROFILE", uh)
	t.Setenv("KUBECONFIG", "")
	t.Setenv("DKCTL_KUBECONFIG_MODE", "")
	path := filepath.Join(uh, "kc.yaml")
	cfg := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: ca
  cluster: {server: %q}
- name: cb
  cluster: {server: "https://127.0.0.1:1"}
users:
- name: u
  user: {token: not-a-real-token}
contexts:
- name: b
  context: {cluster: cb, user: u}
- name: a
  context: {cluster: ca, user: u}
current-context: a
`, server)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return home.Paths{Root: filepath.Join(uh, ".dkctl")}, path
}

func TestTUILookupContext(t *testing.T) {
	p, kc := tuiKubeconfig(t, "https://127.0.0.1:6443")
	args := []string{"--kubeconfig", kc}
	server, err := tuiLookupContext(p, args, "a")
	if err != nil || server != "https://127.0.0.1:6443" {
		t.Fatalf("got %q, %v", server, err)
	}
	_, err = tuiLookupContext(p, args, "nope")
	var nf *tui.ContextNotFoundError
	if !errors.As(err, &nf) || nf.Name != "nope" || !reflect.DeepEqual(nf.Available, []string{"a", "b"}) {
		t.Fatalf("got %v", err)
	}
	// With --kubeconfig, the message names the file and does not suggest
	// 'dkctl use' (the dkctl chain is not used).
	want := `--kubeconfig 파일에 없는 컨텍스트입니다: "nope" (파일: ` + kc + `). 사용 가능: a, b`
	if err.Error() != want || nf.Kubeconfig != kc {
		t.Fatalf("message %q, want %q", err, want)
	}
	if _, err := tuiLookupContext(p, []string{"--kubeconfig=" + kc}, "nope"); err == nil || strings.Contains(err.Error(), "dkctl use") {
		t.Fatalf("--kubeconfig= form: %v", err)
	}
}

func TestTUIProbeAuth(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/version" {
			http.NotFound(w, r)
			return
		}
		if status != http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			reason := map[int]string{401: "Unauthorized", 403: "Forbidden"}[status]
			_, _ = fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":%q,"code":%d}`, reason, status)
			return
		}
		_, _ = w.Write([]byte(`{"major":"1","minor":"37","gitVersion":"v1.37.4"}`))
	}))
	defer srv.Close()
	p, kc := tuiKubeconfig(t, srv.URL)
	args := []string{"--kubeconfig", kc}

	for _, c := range []struct{ status, want int }{{200, 0}, {401, 401}, {403, 403}, {500, 0}} {
		status = c.status
		if got := tuiProbeAuth(p, args, "a"); got != c.want {
			t.Errorf("status %d: probe = %d, want %d", c.status, got, c.want)
		}
	}
}

func TestTUIProbeAuthUnreachableIsNotARejection(t *testing.T) {
	old := tuiProbeTimeout
	tuiProbeTimeout = 2 * time.Second
	t.Cleanup(func() { tuiProbeTimeout = old })
	p, kc := tuiKubeconfig(t, "https://127.0.0.1:1")
	if got := tuiProbeAuth(p, []string{"--kubeconfig", kc}, "a"); got != 0 {
		t.Fatalf("probe = %d", got)
	}
}

func TestTUICompletion(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	out, _, code := run(t, "__complete", "tui", "")
	if code != 0 {
		t.Fatalf("code %d", code)
	}
	for _, want := range []string{"info\t", "version\t", "help\t", ":4"} {
		if !strings.Contains(out, want) {
			t.Errorf("completion lacks %q:\n%s", want, out)
		}
	}

	_, kc := tuiKubeconfig(t, "https://127.0.0.1:6443")
	out, _, _ = run(t, "__complete", "tui", "--kubeconfig", kc, "--context", "")
	if !strings.HasPrefix(out, "a\nb\n") {
		t.Errorf("context completion:\n%s", out)
	}
}

func TestTUICompletionFlagValues(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	directive := func(out string) string {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if strings.HasPrefix(lines[i], ":") {
				return lines[i]
			}
		}
		return ""
	}
	// Flags that take a value: no subcommand suggestions as the value.
	for _, flag := range []string{"-n", "--namespace", "-c", "--command", "--cluster", "--user", "--token", "-l", "--refresh"} {
		out, _, _ := run(t, "__complete", "tui", flag, "")
		if strings.Contains(out, "info\t") || strings.Contains(out, "version\t") {
			t.Errorf("%s: subcommands offered as the value:\n%s", flag, out)
		}
		if d := directive(out); d != ":4" {
			t.Errorf("%s: directive %q, want :4 (no file completion)", flag, d)
		}
	}
	// Path flags keep the shell's file completion.
	for _, flag := range []string{"--kubeconfig", "--logFile"} {
		out, _, _ := run(t, "__complete", "tui", flag, "")
		if strings.Contains(out, "info\t") {
			t.Errorf("%s: subcommands offered as the value:\n%s", flag, out)
		}
		if d := directive(out); d != ":0" {
			t.Errorf("%s: directive %q, want :0 (default file completion)", flag, d)
		}
	}
	// --dkctl-k9s-dir completes directories.
	if out, _, _ := run(t, "__complete", "tui", tui.FlagK9sDir, ""); directive(out) != ":16" {
		t.Errorf("%s: %s", tui.FlagK9sDir, out)
	}
	// After a flag value, subcommands are offered again; after a
	// subcommand, nothing.
	if out, _, _ := run(t, "__complete", "tui", "-n", "default", ""); !strings.Contains(out, "info\t") {
		t.Errorf("after -n default:\n%s", out)
	}
	if out, _, _ := run(t, "__complete", "tui", "info", ""); strings.Contains(out, "version\t") {
		t.Errorf("after info:\n%s", out)
	}
}

func TestTUIHelpHasExample(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	out, _, _ := run(t, "help", "tui")
	for _, want := range []string{"Examples:", "dkctl tui --context", "--dkctl-k9s-dir", "dkctl이 이 디렉터리를 관리합니다"} {
		if !strings.Contains(out, want) {
			t.Errorf("help lacks %q:\n%s", want, out)
		}
	}
}

func TestTUILookupContextMissingKubeconfig(t *testing.T) {
	p, kc := tuiKubeconfig(t, "https://127.0.0.1:6443")
	missing := filepath.Join(filepath.Dir(kc), "missing.kc")
	for _, args := range [][]string{{"--kubeconfig", missing}, {"--kubeconfig=" + missing}} {
		for _, name := range []string{"nope", ""} {
			_, err := tuiLookupContext(p, args, name)
			var kf *tui.KubeconfigNotFoundError
			if !errors.As(err, &kf) || kf.Path != missing {
				t.Fatalf("%v %q: got %v, want a missing-file error", args, name, err)
			}
			if !strings.Contains(err.Error(), "--kubeconfig 파일이 없습니다: "+missing) || strings.Contains(err.Error(), "컨텍스트") {
				t.Fatalf("message %q", err)
			}
		}
	}
	// An existing file and no context name: nothing to look up.
	if s, err := tuiLookupContext(p, []string{"--kubeconfig", kc}, ""); s != "" || err != nil {
		t.Fatalf("got %q, %v", s, err)
	}
}

func TestTUICompletionGlobalFlagsAndEqualsForms(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	_, kc := tuiKubeconfig(t, "https://127.0.0.1:6443")
	lines := func(out string) []string { return strings.Split(strings.TrimSpace(out), "\n") }
	cases := []struct {
		name string
		args []string
		want []string // completion lines, directive last
	}{
		{"--home value", []string{"--home", ""}, []string{":16"}},
		{"--home= value", []string{"--home="}, []string{":16"}},
		{"--log-level value", []string{"--log-level", ""}, []string{"error", "warn", "info", "debug", ":4"}},
		{"--log-level= prefix", []string{"--log-level=d"}, []string{"debug", ":4"}},
		{"--kubeconfig= value", []string{"--kubeconfig="}, []string{":0"}},
		{"--logFile= value", []string{"--logFile=/tmp/x"}, []string{":0"}},
		{"--dkctl-k9s-dir= value", []string{tui.FlagK9sDir + "="}, []string{":16"}},
		{"--namespace= value", []string{"--namespace="}, []string{":4"}},
		{"--context= value", []string{"--kubeconfig", kc, "--context="}, []string{"a", "b", ":4"}},
		{"--context= prefix with --kubeconfig=", []string{"--kubeconfig=" + kc, "--context=b"}, []string{"b", ":4"}},
		{"after --home X", []string{"--home", t.TempDir(), ""}, []string{"info\tk9s 설정·로그 경로 출력", "version\tk9s 버전 출력", "help\tk9s 도움말", ":4"}},
		{"after --log-level=debug", []string{"--log-level=debug", "v"}, []string{"version\tk9s 버전 출력", ":4"}},
		{"--home after --log-level", []string{"--log-level", "debug", "--home", ""}, []string{":16"}},
		{"--log-level= after --home=", []string{"--home=/x", "--log-level=w"}, []string{"warn", ":4"}},
		// After a k9s argument the global flags go to k9s: no values.
		{"--home after -c pods", []string{"-c", "pods", "--home", ""}, []string{":4"}},
		{"--log-level after -c pods", []string{"-c", "pods", "--log-level", ""}, []string{":4"}},
		{"--log-level= after -c pods", []string{"-c", "pods", "--log-level="}, []string{":4"}},
		{"--home= after --readonly", []string{"--readonly", "--home="}, []string{":4"}},
		{"--log-level as the --home value", []string{"--home", "--log-level", ""}, []string{"info\tk9s 설정·로그 경로 출력", "version\tk9s 버전 출력", "help\tk9s 도움말", ":4"}},
		{"after -c pods --home X", []string{"-c", "pods", "--home", "/x", ""}, []string{":4"}},
	}
	for _, c := range cases {
		out, _, code := run(t, append([]string{"__complete", "tui"}, c.args...)...)
		got := lines(out)
		// Drop cobra's trailing "Completion ended with directive" note.
		if n := len(got); n > 0 && strings.HasPrefix(got[n-1], "Completion ended") {
			got = got[:n-1]
		}
		if code != 0 || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q (code %d), want %q", c.name, got, code, c.want)
		}
	}
}

func TestConfigApplyRefusesUnsafeK9sDir(t *testing.T) {
	uh := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(k, uh)
	}
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "K9S_LOGS_DIR", "KUBECONFIG"} {
		t.Setenv(k, "")
	}
	dk := filepath.Join(uh, ".dkctl")
	t.Setenv("DKCTL_HOME", dk)
	mine := filepath.Join(uh, "my-k9s")
	t.Setenv("K9S_CONFIG_DIR", mine)
	const cfg = "# mine\nk9s: {}\n"
	overrides := filepath.Join(dk, "overrides", "k9s")
	for _, d := range []string{mine, overrides} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "config.yaml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ dir, want string }{
		{"~", "--k9s-dir 값으로 쓸 수 없는 디렉터리입니다: " + uh},
		{uh, "--k9s-dir 값으로 쓸 수 없는 디렉터리입니다"},
		{filepath.Join(uh, ".config", "k9s"), "--k9s-dir 값으로 k9s 기본 설정 디렉터리는 쓸 수 없습니다"},
		{mine, "--k9s-dir 값으로 K9S_CONFIG_DIR에 설정된 개인 k9s 설정 디렉터리는 쓸 수 없습니다: " + mine},
		{overrides, "--k9s-dir 값으로 쓸 수 없는 디렉터리입니다: " + overrides},
		{filepath.Join(dk, "cache"), "dkctl 홈 안에서 dkctl이 다른 데이터"},
		{filepath.Join(dk, "standard"), "dkctl 홈 안에서 dkctl이 다른 데이터"},
		{filepath.Join(uh, "Library", "Application Support"), "--k9s-dir 값으로 쓸 수 없는 디렉터리입니다"},
		{filepath.Join(uh, ".local", "share"), "--k9s-dir 값으로 쓸 수 없는 디렉터리입니다"},
		{"~/.cache", "--k9s-dir 값으로 쓸 수 없는 디렉터리입니다"},
	} {
		_, stderr, code := run(t, "config", "apply", "--k9s-dir", c.dir)
		if code != 1 || !strings.Contains(stderr, c.want) {
			t.Errorf("%s: code %d stderr %q, want %q", c.dir, code, stderr, c.want)
		}
	}
	for _, d := range []string{mine, overrides} {
		if bb, _ := os.ReadFile(filepath.Join(d, "config.yaml")); string(bb) != cfg {
			t.Errorf("%s/config.yaml rewritten: %q", d, bb)
		}
	}
	if _, err := os.Stat(filepath.Join(uh, "config.yaml")); err == nil {
		t.Error("config.yaml written into the user home")
	}
}

// The tui auto-apply hook, which tui.Run calls for every invocation
// (info/version/help included), prints the kubeconfig command-path warning
// of interactive commands (spec 6.1.3).
func TestTUIHookWarnsCommandPathMismatch(t *testing.T) {
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	data, err := os.ReadFile(filepath.Join("..", "..", "test", "testdata", "kubeconfig", "dkctl-sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Kubeconfig(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "dkctl-new")
	orig := kubeconfig.ExecutableFunc
	kubeconfig.ExecutableFunc = func() (string, error) { return exe, nil }
	t.Cleanup(func() { kubeconfig.ExecutableFunc = orig })
	var errb bytes.Buffer
	prev := stdTUIStderr
	stdTUIStderr = &errb
	t.Cleanup(func() { stdTUIStderr = prev })

	if tuiAutoApply == nil {
		t.Fatal("tui auto-apply hook not wired")
	}
	if synced, err := tuiAutoApply(p, p.K9sDir()); synced || err != nil {
		t.Fatalf("unsynced home: %v %v", synced, err)
	}
	if !strings.Contains(errb.String(), kubeconfig.CommandPathWarning("dkctl", exe)) {
		t.Fatalf("command-path warning missing: %q", errb.String())
	}
}
