// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ideyedi/dkctl/internal/buildinfo"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/logx"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

// devEnvVars are the dkctl, kubectl and k9s variables of a developer's
// environment that change what the commands under test do (the same ones
// testenv.New clears).
var devEnvVars = []string{
	"DKCTL_HOME", "DKCTL_KUBECONFIG_MODE", "DKCTL_NONINTERACTIVE", "DKCTL_EXEC_LOG",
	"DKCTL_LOG_LEVEL", "DKCTL_EXTRA_ENDPOINT_HOSTS", "DKCTL_TEST_ALLOWED_SIGNERS",
	"KUBERC", "KUBECTL_KUBERC", "KUBECACHEDIR", "K9S_CONFIG_DIR", "K9S_LOGS_DIR", "K9S_SKIN",
}

// TestMain keeps the package's tests off the developer's environment: the
// variables above and KUBECONFIG are removed, and HOME and the AWS files
// point into a temp dir, so no test reads or writes the real ~/.kube, ~/.aws or
// ~/.dkctl. Tests that need other values set them with t.Setenv.
func TestMain(m *testing.M) {
	os.Exit(runIsolated(m))
}

func runIsolated(m *testing.M) int {
	uh, err := os.MkdirTemp("", "dkctl-cli-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(uh) }()
	for _, k := range append(devEnvVars, "AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_REGION", "AWS_DEFAULT_REGION",
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "KUBECONFIG") {
		_ = os.Unsetenv(k)
	}
	for k, v := range map[string]string{
		"HOME":                        uh,
		"USERPROFILE":                 uh,
		"AWS_CONFIG_FILE":             filepath.Join(uh, ".aws", "config"),
		"AWS_SHARED_CREDENTIALS_FILE": filepath.Join(uh, ".aws", "credentials"),
	} {
		_ = os.Setenv(k, v)
	}
	return m.Run()
}

func run(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	app := &App{Out: &out, ErrOut: &errb, In: strings.NewReader("")}
	root := NewRootCommand(app)
	root.SetArgs(args)
	err := root.Execute()
	if err != nil {
		errb.WriteString(err.Error())
	}
	return out.String(), errb.String(), ExitCode(err)
}

func TestVersionJSON(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	out, _, code := run(t, "version", "-o", "json")
	if code != 0 {
		t.Fatalf("code %d", code)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("bad json: %v\n%s", err, out)
	}
	if m["kubectl"] != "v1.37.4" {
		t.Fatalf("kubectl=%v", m["kubectl"])
	}
}

func TestConfigPathHonoursHomeFlag(t *testing.T) {
	h := t.TempDir()
	t.Setenv("DKCTL_HOME", "")
	out, _, code := run(t, "--home", h, "config", "path")
	if code != 0 || !strings.Contains(out, h) {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestBadLogLevel(t *testing.T) {
	_, _, code := run(t, "--log-level", "nope", "version")
	if code != 1 {
		t.Fatalf("code %d", code)
	}
}

// A mistyped subcommand of a group fails with exit 1 instead of printing
// the group help with exit 0; the bare group still prints its help.
func TestUnknownSubcommandFails(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	for _, c := range []struct {
		args    []string
		path    string
		suggest string
	}{
		{[]string{"cache", "clr"}, "dkctl cache", "clear"},
		{[]string{"config", "snyc"}, "dkctl config", "sync"},
		{[]string{"shim", "instal"}, "dkctl shim", "install"},
		{[]string{"completion", "bsh"}, "dkctl completion", "bash"},
		{[]string{"foo"}, "dkctl", ""},
	} {
		out, errOut, code := run(t, c.args...)
		if code != 1 {
			t.Errorf("%q: code %d, out %q", c.args, code, out)
			continue
		}
		want := c.path + "에 " + `"` + c.args[len(c.args)-1] + `" 명령이 없습니다`
		if !strings.Contains(errOut, want) || !strings.Contains(errOut, c.suggest) {
			t.Errorf("%q: error %q lacks %q / %q", c.args, errOut, want, c.suggest)
		}
	}
	for _, g := range []string{"cache", "config", "auth", "eks", "shim", "completion"} {
		out, _, code := run(t, g)
		if code != 0 || !strings.Contains(out, "dkctl "+g+" [명령]") {
			t.Errorf("%s: code %d, help %q", g, code, out)
		}
	}
}

// Help output uses Korean for the help flag and cobra's default commands.
func TestHelpIsLocalized(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"use", "--help"}, {"completion", "--help"}} {
		out, _, code := run(t, args...)
		if code != 0 {
			t.Fatalf("%q: code %d", args, code)
		}
		if strings.Contains(out, "help for") || !strings.Contains(out, "도움말 출력") {
			t.Errorf("%q: help flag not localized:\n%s", args, out)
		}
	}
	out, _, _ := run(t, "--help")
	for _, want := range []string{"명령의 도움말을 출력합니다", "셸 자동 완성 스크립트를 출력합니다", "사용법:", "명령:", "플래그:", `명령별 도움말: "dkctl [명령] --help"`} {
		if !strings.Contains(out, want) {
			t.Errorf("root help lacks %q:\n%s", want, out)
		}
	}
	out, _, _ = run(t, "completion", "--help")
	if !strings.Contains(out, "bash 자동 완성 스크립트를 출력합니다") || !strings.Contains(out, "전역 플래그:") || strings.Contains(out, "Usage:") {
		t.Errorf("completion help not localized:\n%s", out)
	}
}

// cobra/pflag usage errors reach the user in Korean, with the command help.
func TestExecuteTranslatesUsageErrors(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"version", "-o"}, "-o 플래그 값이 없습니다. 'dkctl version --help'로 사용법을 확인하세요"},
		{[]string{"--nope"}, "알 수 없는 플래그: --nope"},
		{[]string{"version", "-x"}, "알 수 없는 플래그: -x"},
		{[]string{"--home"}, "--home 플래그 값이 없습니다"},
		// Extra args of a leaf command (cobra.NoArgs) are not subcommands.
		{[]string{"version", "extra"}, `dkctl version 명령은 인자를 받지 않습니다: "extra". 'dkctl version --help'로 사용법을 확인하세요`},
		{[]string{"config", "sync", "stable"}, `dkctl config sync 명령은 인자를 받지 않습니다: "stable"`},
		{[]string{"completion", "bash", "extra"}, `dkctl completion bash 명령은 인자를 받지 않습니다: "extra"`},
		// pflag's *InvalidValueError (it has Unwrap) is translated too.
		{[]string{"use", "alpha", "--rw=maybe"}, `--rw 플래그 값이 올바르지 않습니다: "maybe" (true 또는 false를 지정하세요). 'dkctl use --help'로 사용법을 확인하세요`},
		{[]string{"version", "--output"}, "--output 플래그 값이 없습니다"},
		// The same hinted forms for a bad -o value and an empty global
		// flag value; kubectl's help is upstream's, so it points to dkctl's.
		{[]string{"version", "-o", "yaml"}, `-o 플래그 값이 올바르지 않습니다: "yaml" (text, json 중 하나를 지정하세요). 'dkctl version --help'로 사용법을 확인하세요`},
		{[]string{"--home=", "config", "path"}, "--home 플래그 값이 없습니다. 'dkctl config path --help'로 사용법을 확인하세요"},
		{[]string{"--log-level=", "version"}, "--log-level 플래그 값이 없습니다. 'dkctl version --help'로 사용법을 확인하세요"},
		{[]string{"kubectl", "--home=", "version"}, "--home 플래그 값이 없습니다. 'dkctl --help'로 사용법을 확인하세요"},
	} {
		var out, errb bytes.Buffer
		code := execute(&App{Out: &out, ErrOut: &errb, In: strings.NewReader("")}, c.args)
		if code != 1 || !strings.Contains(errb.String(), "오류: "+c.want) {
			t.Errorf("%q: code %d stderr %q, want %q", c.args, code, errb.String(), c.want)
		}
		if strings.Contains(errb.String(), "invalid") || strings.Contains(errb.String(), "unknown") {
			t.Errorf("%q: English left in %q", c.args, errb.String())
		}
		if strings.Contains(errb.String(), "\n\n") {
			t.Errorf("%q: multi-line error %q", c.args, errb.String())
		}
	}
}

func TestUserMessage(t *testing.T) {
	cmd := &cobra.Command{Use: "use"}
	for _, c := range []struct {
		err  error
		want string
	}{
		{errors.New("accepts 1 arg(s), received 0"), "인자 개수가 맞지 않습니다: 1개가 필요한데 0개를 받았습니다. 'use --help'로 사용법을 확인하세요"},
		{errors.New("requires at least 2 arg(s), only received 1"), "인자가 부족합니다: 최소 2개가 필요한데 1개를 받았습니다"},
		{errors.New("accepts at most 1 arg(s), received 3"), "인자가 너무 많습니다: 최대 1개까지 받는데 3개를 받았습니다"},
		// The error names another command than cmd: not a leaf's extra arg.
		{errors.New("unknown command \"x\" for \"dkctl\"\n\nDid you mean this?\n\ty\n"), `dkctl에 "x" 명령이 없습니다. 'dkctl --help'로 명령 목록을 확인하세요`},
		{errors.New(`unknown command "x" for "use"`), `use 명령은 인자를 받지 않습니다: "x". 'use --help'로 사용법을 확인하세요`},
		// The text form, when the error is not a *pflag.InvalidValueError.
		{errors.New(`invalid argument "q" for "-r, --rw" flag: strconv.ParseBool: parsing "q": invalid syntax`), `--rw 플래그 값이 올바르지 않습니다: "q". 'use --help'로 사용법을 확인하세요`},
		{pflagValueError(t, "rw", "bool", "q"), `--rw 플래그 값이 올바르지 않습니다: "q" (true 또는 false를 지정하세요). 'use --help'로 사용법을 확인하세요`},
		{pflagValueError(t, "max", "int", "x"), `--max 플래그 값이 올바르지 않습니다: "x" (정수를 지정하세요)`},
		{pflagValueError(t, "wait", "duration", "soon"), `--wait 플래그 값이 올바르지 않습니다: "soon" (30s, 5m 같은 기간을 지정하세요)`},
		// A wrapped error that only looks like a cobra error is left alone.
		{fmt.Errorf("x: %w", errors.New("accepts 1 arg(s), received 0")), "x: accepts 1 arg(s), received 0"},
	} {
		if got := userMessage(cmd, c.err); !strings.HasPrefix(got, c.want) {
			t.Errorf("userMessage(%q) = %q, want prefix %q", c.err, got, c.want)
		}
	}
}

// pflagValueError returns the real error pflag gives for --name=value on a
// flag of type typ (a *pflag.InvalidValueError).
func pflagValueError(t *testing.T, name, typ, value string) error {
	t.Helper()
	fs := pflag.NewFlagSet("t", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	switch typ {
	case "bool":
		fs.Bool(name, false, "")
	case "int":
		fs.Int(name, 0, "")
	case "duration":
		fs.Duration(name, 0, "")
	}
	err := fs.Parse([]string{"--" + name + "=" + value})
	var ive *pflag.InvalidValueError
	if !errors.As(err, &ive) || errors.Unwrap(err) == nil {
		t.Fatalf("not an unwrapping InvalidValueError: %T %v", err, err)
	}
	return err
}

// "dkctl help <topic>" fails for a topic that names no command, and still
// prints the help of real commands.
func TestHelpUnknownTopic(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"help", "foo"}, `오류: dkctl에 "foo" 명령이 없습니다`},
		{[]string{"help", "cache", "clr"}, `오류: dkctl cache에 "clr" 명령이 없습니다(비슷한 명령: clear)`},
		{[]string{"help", "config", "snyc", "x"}, `오류: dkctl config에 "snyc" 명령이 없습니다(비슷한 명령: sync)`},
		// Leftover args after a leaf topic are a typo too.
		{[]string{"help", "version", "extra"}, `오류: dkctl version 명령에는 하위 명령이 없습니다: "extra"`},
		{[]string{"help", "config", "sync", "extra"}, `오류: dkctl config sync 명령에는 하위 명령이 없습니다: "extra". 'dkctl config sync --help'로 사용법을 확인하세요`},
	} {
		var out, errb bytes.Buffer
		code := execute(&App{Out: &out, ErrOut: &errb, In: strings.NewReader("")}, c.args)
		if code != 1 || !strings.Contains(errb.String(), c.want) || out.Len() != 0 {
			t.Errorf("%q: code %d stdout %q stderr %q, want %q", c.args, code, out.String(), errb.String(), c.want)
		}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"help"}, "dkctl [명령]"},
		{[]string{"help", "cache"}, "dkctl cache [명령]"},
		{[]string{"help", "cache", "clear"}, "dkctl cache clear"},
		{[]string{"help", "config", "sync"}, "dkctl config sync"},
		// kubectl and tui pass the rest to upstream, which has its own
		// subcommands: wrapper help plus a pointer to the upstream help.
		{[]string{"help", "kubectl", "get"}, "\n하위 명령의 도움말: 'dkctl kubectl get --help'\n"},
		{[]string{"help", "tui", "info"}, "\n하위 명령의 도움말: 'dkctl tui info --help'\n"},
	} {
		var out, errb bytes.Buffer
		code := execute(&App{Out: &out, ErrOut: &errb, In: strings.NewReader("")}, c.args)
		if code != 0 || !strings.Contains(out.String(), c.want) || errb.Len() != 0 {
			t.Errorf("%q: code %d stdout %q stderr %q", c.args, code, out.String(), errb.String())
		}
	}
}

// No help page carries cobra/pflag English: flag defaults read
// "(기본값: …)" and the per-shell completion commands have Korean help.
func TestHelpHasNoCobraEnglish(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	var walk func(c *cobra.Command) [][]string
	walk = func(c *cobra.Command) [][]string {
		path := strings.Fields(c.CommandPath())[1:]
		all := [][]string{append(path, "--help")}
		for _, sub := range c.Commands() {
			if sub.Name() == "kubectl" || sub.Name() == "tui" || sub.Hidden {
				continue // upstream kubectl and k9s help
			}
			all = append(all, walk(sub)...)
		}
		return all
	}
	pages := walk(NewRootCommand(&App{Out: io.Discard, ErrOut: io.Discard}))
	if len(pages) < 20 {
		t.Fatalf("only %d help pages", len(pages))
	}
	for _, args := range pages {
		out, _, code := run(t, args...)
		if code != 0 {
			t.Errorf("%q: code %d", args, code)
			continue
		}
		for _, bad := range []string{"(default", "Generate the autocompletion", "help for", "Usage:", "Flags:", "Available Commands", "for more information", "Help about"} {
			if strings.Contains(out, bad) {
				t.Errorf("%q: help has %q:\n%s", args, bad, out)
			}
		}
	}
	out, _, _ := run(t, "--help")
	if !strings.Contains(out, `로그 레벨: error|warn|info|debug (기본값: "warn")`) {
		t.Errorf("log-level default not localized:\n%s", out)
	}
	for _, sh := range []string{"bash", "zsh", "fish", "powershell"} {
		out, _, _ := run(t, "completion", sh, "--help")
		if !strings.Contains(out, "자동 완성 스크립트를 출력합니다.") || !strings.Contains(out, "dkctl completion "+sh) {
			t.Errorf("%s: completion help not localized:\n%s", sh, out)
		}
	}
}

// Permission errors on local files name the path and say what to do.
func TestUserMessagePermissionHint(t *testing.T) {
	pe := &fs.PathError{Op: "open", Path: "/h/kubeconfig.lock", Err: fs.ErrPermission}
	got := userMessage(nil, pe)
	if !strings.Contains(got, "/h/kubeconfig.lock") || !strings.HasSuffix(got, permissionHint) {
		t.Fatalf("got %q", got)
	}
	// The path is added when the wrapping message lacks it.
	got = userMessage(nil, fmt.Errorf("잠금 실패: %w", &fs.PathError{Op: "mkdir", Path: "/h/bin", Err: errors.New("x")}))
	if strings.Contains(got, permissionHint) {
		t.Fatalf("non-permission error got the hint: %q", got)
	}
	got = userMessage(nil, &wrapNoPath{pe})
	if !strings.Contains(got, "(/h/kubeconfig.lock)") || !strings.HasSuffix(got, permissionHint) {
		t.Fatalf("got %q", got)
	}
}

type wrapNoPath struct{ err error }

func (w *wrapNoPath) Error() string { return "kubeconfig 잠금 실패" }
func (w *wrapNoPath) Unwrap() error { return w.err }

// logLevelEnabled reports whether the dkctl logger emits l.
func logLevelEnabled(l slog.Level) bool { return logx.L().Enabled(context.Background(), l) }

// --log-level reaches child processes through DKCTL_LOG_LEVEL, which is
// used when the flag is absent (the exec plugin `dkctl eks token`).
func TestLogLevelPropagatesThroughEnv(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	t.Setenv(logx.EnvLevel, "")
	t.Cleanup(func() { _ = logx.SetLevel("warn") })

	if _, _, code := run(t, "--log-level", "debug", "version"); code != 0 {
		t.Fatalf("code %d", code)
	}
	if got := os.Getenv(logx.EnvLevel); got != "debug" {
		t.Fatalf("%s=%q", logx.EnvLevel, got)
	}

	_ = logx.SetLevel("warn")
	t.Setenv(logx.EnvLevel, "info")
	if _, _, code := run(t, "version"); code != 0 {
		t.Fatalf("code %d", code)
	}
	if !logLevelEnabled(slog.LevelInfo) || logLevelEnabled(slog.LevelDebug) {
		t.Fatal("DKCTL_LOG_LEVEL=info not applied")
	}
	// The flag wins over the environment.
	if _, _, code := run(t, "--log-level", "error", "version"); code != 0 || logLevelEnabled(slog.LevelWarn) {
		t.Fatalf("flag did not override env (code %d)", code)
	}

	// An invalid value is warned about once and the default level used;
	// it is removed so children do not warn again.
	_ = logx.SetLevel("debug")
	t.Setenv(logx.EnvLevel, "nope")
	out, errOut, code := run(t, "version")
	want := "경고: DKCTL_LOG_LEVEL 값을 무시하고 기본 로그 레벨(warn)을 씁니다: 알 수 없는 로그 레벨 \"nope\" (error|warn|info|debug)\n"
	if code != 0 || errOut != want || !strings.Contains(out, "dkctl:") {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
	if !logLevelEnabled(slog.LevelWarn) || logLevelEnabled(slog.LevelInfo) {
		t.Fatal("default level not applied")
	}
	if v, ok := os.LookupEnv(logx.EnvLevel); ok {
		t.Fatalf("%s still set: %q", logx.EnvLevel, v)
	}

	// The stripped form (kubectl, tui) exports it too.
	t.Setenv(logx.EnvLevel, "")
	if err := (&App{}).applyStripped(GlobalFlags{LogLevel: "debug"}); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv(logx.EnvLevel); got != "debug" {
		t.Fatalf("stripped: %s=%q", logx.EnvLevel, got)
	}
}

// kubectl and tui parse no flags (DisableFlagParsing): a valid --log-level
// they receive, after the command name or before it, wins over an invalid
// DKCTL_LOG_LEVEL in the root PersistentPreRunE.
func TestStrippedLogLevelOverridesEnv(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	t.Cleanup(func() { _ = logx.SetLevel("warn") })
	for _, name := range []string{"tui", "kubectl"} {
		for _, args := range [][]string{
			{"--log-level", "debug", "info"},
			{"--log-level=debug", "info"},
			{"--home", t.TempDir(), "--log-level", "debug"},
		} {
			t.Setenv(logx.EnvLevel, "bogus")
			_ = logx.SetLevel("warn")
			root := NewRootCommand(&App{Out: io.Discard, ErrOut: io.Discard, In: strings.NewReader("")})
			cmd := findCommand(root, name)
			if cmd == nil || !cmd.DisableFlagParsing {
				t.Fatalf("%s: not a DisableFlagParsing command", name)
			}
			if err := root.PersistentPreRunE(cmd, args); err != nil {
				t.Fatalf("%s %q: %v", name, args, err)
			}
			if !logLevelEnabled(slog.LevelDebug) || os.Getenv(logx.EnvLevel) != "debug" {
				t.Fatalf("%s %q: level not applied (env %q)", name, args, os.Getenv(logx.EnvLevel))
			}
		}
		// Without a level flag the invalid environment value is only
		// warned about; an invalid flag value still fails.
		t.Setenv(logx.EnvLevel, "bogus")
		var stderr bytes.Buffer
		root := NewRootCommand(&App{Out: io.Discard, ErrOut: &stderr, In: strings.NewReader("")})
		cmd := findCommand(root, name)
		if err := root.PersistentPreRunE(cmd, []string{"info"}); err != nil || !strings.Contains(stderr.String(), "경고: "+logx.EnvLevel) {
			t.Fatalf("%s: env %v, stderr %q", name, err, stderr.String())
		}
		// A level flag without a value is a usage error.
		for _, args := range [][]string{{"--log-level"}, {"--log-level="}, {"--home", t.TempDir(), "--log-level"}} {
			if err := root.PersistentPreRunE(cmd, args); err == nil || !strings.Contains(err.Error(), "--log-level 플래그 값이 없습니다") || ExitCode(err) != 1 {
				t.Fatalf("%s %q: missing value error %v", name, args, err)
			}
		}
		t.Setenv(logx.EnvLevel, "")
		if err := root.PersistentPreRunE(cmd, []string{"--log-level", "loud"}); err == nil {
			t.Fatalf("%s: invalid flag value accepted", name)
		}
	}
	// The global-flag form before the command name: cobra hands
	// "dkctl --log-level debug tui info" to tui with the flag in args.
	t.Setenv(logx.EnvLevel, "bogus")
	_ = logx.SetLevel("warn")
	root := NewRootCommand(&App{Out: io.Discard, ErrOut: io.Discard, In: strings.NewReader("")})
	cmd, rest, err := root.Find([]string{"--log-level", "debug", "tui", "info"})
	if err != nil || cmd.Name() != "tui" || strings.Join(rest, " ") != "--log-level debug info" {
		t.Fatalf("find: %v %q %v", cmd, rest, err)
	}
	if err := root.PersistentPreRunE(cmd, rest); err != nil || !logLevelEnabled(slog.LevelDebug) {
		t.Fatalf("flag before tui: %v", err)
	}
}

// An invalid DKCTL_LOG_LEVEL must not break the exec plugin (6.1.4): the
// ExecCredential is still written, with one warning on stderr.
func TestInvalidEnvLogLevelKeepsEksTokenWorking(t *testing.T) {
	uh := t.TempDir()
	t.Setenv("DKCTL_HOME", filepath.Join(uh, "dkctl"))
	cfg := filepath.Join(uh, "aws-config")
	if err := os.WriteFile(cfg, []byte("[profile static]\naws_access_key_id = AKIAIOSFODNN7EXAMPLE\naws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", cfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(uh, "aws-credentials"))
	t.Setenv(logx.EnvLevel, "verbose")
	t.Cleanup(func() { _ = logx.SetLevel("warn") })
	out, errOut, code := run(t, "eks", "token", "--cluster-name", "alpha-eks", "--region", "us-east-1", "--profile", "static")
	if code != 0 || !strings.Contains(out, `"kind":"ExecCredential"`) {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
	if strings.Count(errOut, "\n") != 1 || !strings.HasPrefix(errOut, "경고: "+logx.EnvLevel+" ") {
		t.Fatalf("stderr %q", errOut)
	}
}

func TestEmptyLogLevelIsUsageError(t *testing.T) {
	t.Setenv(logx.EnvLevel, "")
	_, errOut, code := run(t, "--log-level=", "version")
	if code != 1 || !strings.Contains(errOut, "--log-level 플래그 값이 없습니다") {
		t.Fatalf("code %d err %q", code, errOut)
	}
}

// Home-writing commands warn once about a group/other writable home
// (spec 5.5.1); version and doctor do not.
func TestUnsafeHomeWarning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	h := filepath.Join(t.TempDir(), "dk")
	if err := os.Mkdir(h, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(h, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DKCTL_HOME", h)
	_, errOut, code := run(t, "shim", "uninstall")
	if code != 0 || strings.Count(errOut, "dkctl 홈이 안전하지 않습니다") != 1 || !strings.Contains(errOut, "k9s 플러그인") {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	_, errOut, _ = run(t, "version")
	if strings.Contains(errOut, "안전하지 않습니다") {
		t.Fatalf("version warned: %q", errOut)
	}
	if err := os.Chmod(h, 0o700); err != nil {
		t.Fatal(err)
	}
	_, errOut, _ = run(t, "shim", "uninstall")
	if strings.Contains(errOut, "안전하지 않습니다") {
		t.Fatalf("safe home warned: %q", errOut)
	}
}

// version reports the repository and ref the standard commit came from.
func TestVersionEffectiveConfigSource(t *testing.T) {
	h := t.TempDir()
	t.Setenv("DKCTL_HOME", h)
	p := home.Paths{Root: h}
	versionJSON := func() map[string]any {
		t.Helper()
		out, _, code := run(t, "version", "-o", "json")
		if code != 0 {
			t.Fatalf("code %d", code)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := versionJSON()
	if m["configRepo"] != buildinfo.ConfigRepoURL || m["configRef"] != buildinfo.DefaultConfigRef {
		t.Fatalf("defaults: %v", m)
	}

	uc := userconfig.New()
	uc.Standard = userconfig.StandardRef{Repo: "https://user:pw@example.com/team/cfg.git", Ref: "v2"}
	if err := userconfig.SaveTo(p, uc); err != nil {
		t.Fatal(err)
	}
	m = versionJSON()
	if repo, _ := m["configRepo"].(string); !strings.Contains(repo, "example.com/team/cfg.git") || strings.Contains(repo, "pw") || m["configRef"] != "v2" {
		t.Fatalf("pin: %v", m)
	}

	if err := os.MkdirAll(p.StandardDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	state := `{"formatVersion":1,"repo":"/srv/local-cfg","ref":"main","commit":"999b408","files":{}}`
	if err := os.WriteFile(p.StateFile(), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	m = versionJSON()
	if m["configRepo"] != "/srv/local-cfg" || m["configRef"] != "main" || m["standardCommit"] != "999b408" {
		t.Fatalf("state: %v", m)
	}
}

// shim install prints the PATH hint only when needed, and uninstall says
// when there was nothing to remove.
func TestShimCommandMessages(t *testing.T) {
	h := t.TempDir()
	t.Setenv("DKCTL_HOME", h)
	bin := home.Paths{Root: h}.BinDir()

	t.Setenv("PATH", "/usr/bin")
	out, _, code := run(t, "shim", "install")
	if code != 0 || !strings.Contains(out, "PATH에 다음 경로를 추가하려면 'dkctl env' 출력을 셸 설정에 넣으세요: "+bin) {
		t.Fatalf("code %d out %q", code, out)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin")
	out, _, code = run(t, "shim", "install")
	if code != 0 || strings.Contains(out, "PATH에") {
		t.Fatalf("hint printed with bin on PATH: code %d out %q", code, out)
	}

	if out, _, code = run(t, "shim", "uninstall"); code != 0 || out != "kubectl shim을 삭제했습니다.\n" {
		t.Fatalf("code %d out %q", code, out)
	}
	if out, _, code = run(t, "shim", "uninstall"); code != 0 || out != "설치된 shim이 없습니다.\n" {
		t.Fatalf("second uninstall: code %d out %q", code, out)
	}
}
