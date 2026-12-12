// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Home paths with characters that need quoting in every shell.
var trickyNames = []string{
	"plain",
	"with space",
	"it's",
	`dq"uote`,
	"dollar$HOME",
	"back`tick`",
	"semi;colon",
	`back\slash`,
	"all ' \" $x `y` ;z",
}

func TestQuoteFunctions(t *testing.T) {
	cases := []struct {
		f    func(string) string
		in   string
		want string
	}{
		{posixQuote, "a b", `'a b'`},
		{posixQuote, "it's", `'it'\''s'`},
		{posixQuote, "$x`y`", "'$x`y`'"},
		{fishQuote, "it's", `'it\'s'`},
		{fishQuote, `a\b`, `'a\\b'`},
		{fishQuote, "$x", `'$x'`},
		{psQuote, "it's", `'it''s'`},
		{psQuote, "$env:x `n", "'$env:x `n'"},
	}
	for _, c := range cases {
		if got := c.f(c.in); got != c.want {
			t.Errorf("quote(%q)=%q want %q", c.in, got, c.want)
		}
	}
}

func TestMsysPath(t *testing.T) {
	cases := map[string]string{
		`C:\Users\me\.dkctl\bin`: "/c/Users/me/.dkctl/bin",
		`d:\x y\bin`:             "/d/x y/bin",
		`\\server\share\bin`:     "//server/share/bin",
		"/already/posix":         "/already/posix",
		`E:\`:                    "/e/",
	}
	for in, want := range cases {
		if got := msysPath(in); got != want {
			t.Errorf("msysPath(%q)=%q want %q", in, got, want)
		}
	}
}

func TestRenderEnvShells(t *testing.T) {
	s := envSpec{Kubeconfig: "/h/kubeconfig:/u/.kube/config", BinDir: "/h/bin", GOOS: "linux"}
	cases := map[string]string{
		"bash":       "export KUBECONFIG='/h/kubeconfig:/u/.kube/config'\nexport PATH='/h/bin':\"$PATH\"\n",
		"zsh":        "export KUBECONFIG='/h/kubeconfig:/u/.kube/config'\nexport PATH='/h/bin':\"$PATH\"\n",
		"fish":       "set -gx KUBECONFIG '/h/kubeconfig:/u/.kube/config'\nset -gx PATH '/h/bin' $PATH\n",
		"powershell": "$env:KUBECONFIG = '/h/kubeconfig:/u/.kube/config'\n$env:Path = '/h/bin' + [IO.Path]::PathSeparator + $env:Path\n",
	}
	for shell, want := range cases {
		got, err := renderEnv(shell, s)
		if err != nil {
			t.Fatalf("%s: %v", shell, err)
		}
		if got != want {
			t.Errorf("%s:\n%s\nwant:\n%s", shell, got, want)
		}
	}
}

func TestRenderEnvWindowsBash(t *testing.T) {
	s := envSpec{
		Kubeconfig: `C:\Users\me\.dkctl\kubeconfig;C:\Users\me\.kube\config`,
		BinDir:     `C:\Users\me\.dkctl\bin`,
		GOOS:       "windows",
	}
	got, err := renderEnv("bash", s)
	if err != nil {
		t.Fatal(err)
	}
	want := "export KUBECONFIG='C:\\Users\\me\\.dkctl\\kubeconfig;C:\\Users\\me\\.kube\\config'\n" +
		"export PATH='/c/Users/me/.dkctl/bin':\"$PATH\"\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// PowerShell keeps native paths.
	got, _ = renderEnv("powershell", s)
	if !strings.Contains(got, `$env:Path = 'C:\Users\me\.dkctl\bin' + [IO.Path]::PathSeparator + $env:Path`) {
		t.Fatalf("powershell: %s", got)
	}
}

func TestRenderEnvErrors(t *testing.T) {
	for _, shell := range []string{"cmd", "tcsh", ""} {
		_, err := renderEnv(shell, envSpec{})
		if err == nil {
			t.Errorf("%q: expected error", shell)
			continue
		}
		if ExitCode(err) != 1 {
			t.Errorf("%q: exit code %d", shell, ExitCode(err))
		}
	}
	_, err := renderEnv("cmd", envSpec{})
	if !strings.Contains(err.Error(), "PowerShell") {
		t.Fatalf("cmd error should point at PowerShell: %v", err)
	}
}

func TestDefaultShell(t *testing.T) {
	if got := defaultShell("windows"); got != "powershell" {
		t.Fatalf("windows: %q", got)
	}
	for shellPath, want := range map[string]string{"/bin/zsh": "zsh", "/usr/bin/fish": "fish", "/bin/bash": "bash", "/bin/sh": "bash", "": "bash"} {
		t.Setenv("SHELL", shellPath)
		if got := defaultShell("linux"); got != want {
			t.Errorf("SHELL=%q: %q want %q", shellPath, got, want)
		}
	}
}

// TestRenderEnvEvalRoundTrip evaluates the generated statements with the
// real shells (when installed) and checks the resulting values, for home
// paths containing characters that need quoting.
func TestRenderEnvEvalRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shells only")
	}
	type shellRun struct {
		name  string
		bin   string
		print string // prints KUBECONFIG then the first PATH entry, NUL separated
	}
	shells := []shellRun{
		{"bash", "bash", `printf '%s\0%s\0' "$KUBECONFIG" "${PATH%%:*}"`},
		{"zsh", "zsh", `printf '%s\0%s\0' "$KUBECONFIG" "${PATH%%:*}"`},
		{"fish", "fish", `printf '%s\0%s\0' "$KUBECONFIG" $PATH[1]`},
	}
	for _, sh := range shells {
		bin, err := exec.LookPath(sh.bin)
		if err != nil {
			t.Logf("%s not installed: skipped", sh.name)
			continue
		}
		for _, n := range trickyNames {
			base := filepath.Join("/tmp", "dk "+n)
			s := envSpec{
				Kubeconfig: base + "/kubeconfig:/u/.kube/config",
				BinDir:     base + "/bin",
				GOOS:       "linux",
			}
			script, err := renderEnv(sh.name, s)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, "-c", script+sh.print)
			cmd.Env = append(os.Environ(), "PATH=/usr/bin:/bin")
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%s %q: %v\nscript:\n%s", sh.name, n, err, script)
			}
			parts := strings.Split(string(out), "\x00")
			if len(parts) < 2 || parts[0] != s.Kubeconfig || parts[1] != s.BinDir {
				t.Errorf("%s %q: got %q, want KUBECONFIG=%q PATH[0]=%q\nscript:\n%s", sh.name, n, parts, s.Kubeconfig, s.BinDir, script)
			}
		}
	}
}

// TestEnvCommand runs `dkctl env` end to end against a temporary home.
func TestEnvCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("covered by renderEnv tests")
	}
	h := filepath.Join(t.TempDir(), "dk home")
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("KUBECONFIG", "")
	t.Setenv("DKCTL_HOME", h)
	out, _, code := run(t, "env", "--shell", "bash")
	if code != 0 {
		t.Fatalf("code %d", code)
	}
	want := "export KUBECONFIG=" + posixQuote(filepath.Join(h, "kubeconfig")) + "\n" +
		"export PATH=" + posixQuote(filepath.Join(h, "bin")) + ":\"$PATH\"\n"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	if _, err := os.Stat(filepath.Join(h, "kubeconfig")); err != nil {
		t.Fatalf("env must create the dkctl kubeconfig: %v", err)
	}
	if _, _, code := run(t, "env", "--shell", "cmd"); code != 1 {
		t.Fatalf("cmd: code %d", code)
	}
}
