// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// `dkctl eks token` rejects empty and malformed values of its required
// flags instead of signing a token for an empty cluster or region.
func TestEKSTokenValidatesArgs(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	t.Setenv(EnvExecLog, "")
	base := func(name, region, profile string) []string {
		return []string{"eks", "token", "--cluster-name", name, "--region", region, "--profile", profile}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{base("", "ap-northeast-2", "p"), "--cluster-name/--region/--profile 값이 비어 있습니다"},
		{base("c", " ", "p"), "--cluster-name/--region/--profile 값이 비어 있습니다"},
		{base("c", "ap-northeast-2", ""), "--cluster-name/--region/--profile 값이 비어 있습니다"},
		{base("c", "us east 1", "p"), `--region 값이 올바르지 않습니다: "us east 1"`},
		{base("c", "AP-NORTHEAST-2", "p"), `--region 값이 올바르지 않습니다: "AP-NORTHEAST-2"`},
	} {
		out, errOut, code := run(t, c.args...)
		if code != 1 || out != "" || !strings.Contains(errOut, c.want) {
			t.Errorf("%q: code %d stdout %q stderr %q", c.args, code, out, errOut)
		}
	}
	// The hint-only flags of development-build kubeconfigs are still
	// accepted, and hidden.
	cmd, _, err := NewRootCommand(&App{}).Find([]string{"eks", "token"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"dkctl-cluster", "dkctl-rw"} {
		if f := cmd.Flags().Lookup(n); f == nil || !f.Hidden {
			t.Errorf("--%s missing or not hidden", n)
		}
	}
}

// With DKCTL_EXEC_LOG (set by dkctl tui) the plugin writes its error to
// that file. Under the k9s screen nothing goes to stderr, so the screen
// stays intact; anywhere else (kubectl edit/exec or a shell plugin started
// from k9s inherit the variable) the error still goes to stderr too
// (spec 6.1.4).
func TestEKSTokenExecLog(t *testing.T) {
	line := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(Z|[+-]\d\d:\d\d) 오류: --region 값이 올바르지 않습니다: "bad region" \(eks token --cluster-name c --profile p\)\n$`)
	for _, screen := range []bool{true, false} {
		t.Run(map[bool]string{true: "k9s-screen", false: "terminal-or-pipe"}[screen], func(t *testing.T) {
			t.Setenv("DKCTL_HOME", t.TempDir())
			logPath := filepath.Join(t.TempDir(), "logs", "k9s", "exec-credential.log")
			t.Setenv(EnvExecLog, logPath)
			old := execLogScreen
			execLogScreen = func(io.Writer) bool { return screen }
			t.Cleanup(func() { execLogScreen = old })
			var out, errb bytes.Buffer
			app := &App{Out: &out, ErrOut: &errb, In: strings.NewReader("")}
			root := NewRootCommand(app)
			root.SetArgs([]string{"eks", "token", "--cluster-name", "c", "--region", "bad region", "--profile", "p", "--dkctl-cluster", "alpha"})
			err := root.Execute()
			if ExitCode(err) != 1 {
				t.Fatalf("exit %d (%v)", ExitCode(err), err)
			}
			var ee *ExitError
			if !errors.As(err, &ee) {
				t.Fatalf("not an exit error: %v", err)
			}
			if screen && (ee.Err != nil || errb.Len() != 0) {
				t.Fatalf("under the k9s screen nothing may reach stderr: err %v stderr %q", ee.Err, errb.String())
			}
			if !screen && (ee.Err == nil || ee.Err.Error() != `--region 값이 올바르지 않습니다: "bad region"`) {
				t.Fatalf("outside the k9s screen the error goes to stderr: %v", ee.Err)
			}
			if out.Len() != 0 {
				t.Fatalf("stdout %q", out.String())
			}
			b, rerr := os.ReadFile(logPath)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if !line.Match(b) {
				t.Fatalf("log %q", b)
			}
			if runtime.GOOS != "windows" {
				if fi, err := os.Stat(logPath); err != nil || fi.Mode().Perm() != 0o600 {
					t.Fatalf("log mode: %v", err)
				}
				if fi, err := os.Stat(filepath.Dir(logPath)); err != nil || fi.Mode().Perm() != 0o700 {
					t.Fatalf("log dir mode: %v", err)
				}
			}
		})
	}
}

// The exec log never follows a symlink: nothing is created or appended
// outside the dkctl home, and the plugin falls back to stderr.
func TestEKSTokenExecLogSymlink(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	dir := filepath.Join(t.TempDir(), "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.log")
	logPath := filepath.Join(dir, "exec-credential.log")
	if err := os.Symlink(outside, logPath); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if _, err := openExecLog(logPath); err == nil || !strings.Contains(err.Error(), "일반 파일이 아니라 열지 않았습니다") {
		t.Fatalf("symlinked log opened: %v", err)
	}
	t.Setenv(EnvExecLog, logPath)
	old := execLogScreen
	execLogScreen = func(io.Writer) bool { return true }
	t.Cleanup(func() { execLogScreen = old })
	_, errOut, code := run(t, "eks", "token", "--cluster-name", "c", "--region", "bad region", "--profile", "p")
	if code != 1 || !strings.Contains(errOut, "--region 값이 올바르지 않습니다") {
		t.Fatalf("code %d stderr %q", code, errOut)
	}
	if _, err := os.Lstat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("link target created: %v", err)
	}
}

// execLog prefixes every complete line with the time and keeps a partial
// line (a prompt) until it is completed or the log is closed.
func TestExecLogLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	l, err := openExecLog(path)
	if err != nil {
		t.Fatal(err)
	}
	l.now = func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }
	for _, s := range []string{"a\nb", "c\n", "prompt: "} {
		if n, err := l.Write([]byte(s)); err != nil || n != len(s) {
			t.Fatalf("write %q: %d %v", s, n, err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	want := "2026-12-12T10:00:00Z a\n2026-12-12T10:00:00Z bc\n2026-12-12T10:00:00Z prompt: \n"
	if string(b) != want {
		t.Fatalf("got %q want %q", b, want)
	}
}
