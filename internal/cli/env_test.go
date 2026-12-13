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
		"bash": "export KUBECONFIG='/h/kubeconfig:/u/.kube/config'\nexport PATH='/h/bin':\"$PATH\"\n",
		"zsh":  "export KUBECONFIG='/h/kubeconfig:/u/.kube/config'\nexport PATH='/h/bin':\"$PATH\"\n",
		"fish": "set -gx KUBECONFIG '/h/kubeconfig:/u/.kube/config'\nset -gx PATH '/h/bin' $PATH\n",
		// pwsh on macOS/Linux: the environment provider is case-sensitive,
		// so the variable must be spelled PATH.
		"powershell": "$env:KUBECONFIG = '/h/kubeconfig:/u/.kube/config'\n$env:PATH = '/h/bin' + [IO.Path]::PathSeparator + $env:PATH\n",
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
	// PowerShell keeps native paths and the spec 5.5.3 spelling $env:Path.
	got, _ = renderEnv("powershell", s)
	want = "$env:KUBECONFIG = 'C:\\Users\\me\\.dkctl\\kubeconfig;C:\\Users\\me\\.kube\\config'\n" +
		"$env:Path = 'C:\\Users\\me\\.dkctl\\bin' + [IO.Path]::PathSeparator + $env:Path\n"
	if got != want {
		t.Fatalf("powershell:\n%s\nwant:\n%s", got, want)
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
	t.Setenv("SHELL", "/bin/tcsh")
	if got, err := defaultShell("windows"); err != nil || got != "powershell" {
		t.Fatalf("windows: %q %v", got, err)
	}
	for shellPath, want := range map[string]string{
		"/bin/zsh": "zsh", "/usr/bin/fish": "fish", "/bin/bash": "bash", "/bin/sh": "bash", "/bin/dash": "bash", "": "bash",
		"/usr/local/bin/pwsh": "powershell", "/opt/microsoft/powershell": "powershell",
	} {
		t.Setenv("SHELL", shellPath)
		if got, err := defaultShell("linux"); err != nil || got != want {
			t.Errorf("SHELL=%q: %q %v want %q", shellPath, got, err, want)
		}
	}
	// An unknown $SHELL is an error with a hint, not bash syntax that the
	// shell cannot evaluate.
	for _, shellPath := range []string{"/bin/tcsh", "/bin/csh", "/usr/bin/nu"} {
		t.Setenv("SHELL", shellPath)
		got, err := defaultShell("linux")
		if err == nil || ExitCode(err) != 1 || !strings.Contains(err.Error(), "지원하지 않는 셸") || !strings.Contains(err.Error(), "--shell bash|zsh|fish|powershell") {
			t.Errorf("SHELL=%q: %q %v", shellPath, got, err)
		}
	}
}

// cleanShell returns a command that runs script with the shell exe
// (one of bash, zsh, sh, dash, ksh, fish) without any user or system
// startup file, so that a developer's .zshenv, $BASH_ENV, $ENV or fish
// config that edits PATH cannot change the result. The environment holds
// only PATH and a fresh, empty HOME (and XDG directories under it).
func cleanShell(t *testing.T, exe, name, script, path string) *exec.Cmd {
	t.Helper()
	var args []string
	switch name {
	case "bash":
		args = []string{"--noprofile", "--norc"}
	case "zsh":
		args = []string{"-f"} // NO_RCS: not even /etc/zshenv or $ZDOTDIR/.zshenv
	case "fish":
		args = []string{"--no-config"}
	}
	// sh, dash and ksh read startup files ($ENV, profiles) only when
	// interactive or a login shell; ENV and BASH_ENV are not set below.
	args = append(args, "-c", script)
	h := t.TempDir()
	cmd := exec.Command(exe, args...) //nolint:gosec // test shells
	cmd.Env = []string{
		"PATH=" + path,
		"HOME=" + h,
		"ZDOTDIR=" + h,
		"XDG_CONFIG_HOME=" + filepath.Join(h, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(h, ".local", "share"),
		"XDG_CACHE_HOME=" + filepath.Join(h, ".cache"),
		"XDG_STATE_HOME=" + filepath.Join(h, ".local", "state"),
	}
	return cmd
}

// TestCleanShellIgnoresStartupFiles checks that cleanShell is immune to a
// developer environment whose startup files change PATH: HOME and ZDOTDIR
// with a .zshenv/.bashrc that prepend to PATH, and BASH_ENV/ENV pointing at
// such a file.
func TestCleanShellIgnoresStartupFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shells only")
	}
	dirty := t.TempDir()
	rc := "export PATH=\"/dirty/bin:$PATH\"\n"
	for _, f := range []string{".zshenv", ".zshrc", ".bashrc", ".bash_profile", ".profile", "env.sh"} {
		if err := os.WriteFile(filepath.Join(dirty, f), []byte(rc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", dirty)
	t.Setenv("ZDOTDIR", dirty)
	t.Setenv("BASH_ENV", filepath.Join(dirty, "env.sh"))
	t.Setenv("ENV", filepath.Join(dirty, "env.sh"))
	for _, name := range []string{"bash", "zsh", "sh", "dash", "ksh"} {
		exe, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		out, err := cleanShell(t, exe, name, `printf '%s' "$PATH"`, "/usr/bin:/bin").Output()
		if err != nil || string(out) != "/usr/bin:/bin" {
			t.Errorf("%s: PATH %q %v", name, out, err)
		}
	}
}

// TestRenderEnvPathEval evaluates the PATH statement with the real shells
// (when installed) for PATH layouts where the bin directory is missing,
// first, or behind other entries. Spec 5.5.3's literal form prepends the
// bin directory to whatever PATH is, so the result is always the bin
// directory followed by the unchanged PATH.
func TestRenderEnvPathEval(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shells only")
	}
	type shellRun struct {
		name, render, print string
		emptyEntries        bool // the shell keeps empty PATH entries as is
	}
	posixPrint := `printf '%s' "$PATH"`
	shells := []shellRun{
		{"bash", "bash", posixPrint, true},
		{"zsh", "zsh", posixPrint, true},
		{"sh", "bash", posixPrint, true},
		{"dash", "bash", posixPrint, true},
		{"ksh", "bash", posixPrint, true},
		{"fish", "fish", `printf '%s' (string join : $PATH)`, false},
	}
	for _, sh := range shells {
		exe, err := exec.LookPath(sh.name)
		if err != nil {
			t.Logf("%s not installed: skipped", sh.name)
			continue
		}
		for _, n := range trickyNames {
			if strings.Contains(n, ":") {
				continue
			}
			bin := filepath.Join("/tmp", "dk "+n, "bin")
			layouts := []string{
				"/usr/bin:/bin",
				bin + ":/usr/bin:/bin",
				"/opt/homebrew/bin:/usr/bin:" + bin + ":/bin",
			}
			if sh.emptyEntries {
				layouts = append(layouts, ":"+bin+"::/usr/bin:/bin:")
			}
			script, err := renderEnv(sh.render, envSpec{Kubeconfig: "/k", BinDir: bin, GOOS: "linux"})
			if err != nil {
				t.Fatal(err)
			}
			for _, layout := range layouts {
				out, err := cleanShell(t, exe, sh.name, script+sh.print, layout).Output()
				if err != nil {
					t.Fatalf("%s %q: %v\nscript:\n%s", sh.name, layout, err, script)
				}
				if want := bin + ":" + layout; string(out) != want {
					t.Errorf("%s PATH=%q:\n got %q\nwant %q\nscript:\n%s", sh.name, layout, out, want, script)
				}
			}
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
			out, err := cleanShell(t, bin, sh.name, script+sh.print, "/usr/bin:/bin").Output()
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
	t.Setenv("PATH", "/usr/bin:/bin")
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

	// The output does not depend on PATH (spec 5.5.3 literal form): the
	// same statements when the bin dir is already first or further back,
	// so the output can be pasted into a shell rc file.
	binDir := filepath.Join(h, "bin")
	for _, layout := range []string{binDir + ":/usr/bin:/bin", "/opt/homebrew/bin:/usr/bin:/bin:" + binDir} {
		t.Setenv("PATH", layout)
		got, _, code := run(t, "env", "--shell", "bash")
		if code != 0 || got != want {
			t.Fatalf("PATH=%q: code %d\ngot:\n%s\nwant:\n%s", layout, code, got, want)
		}
	}

	// Unknown $SHELL without --shell: error with a hint.
	t.Setenv("SHELL", "/bin/tcsh")
	out, errOut, code := run(t, "env")
	if code != 1 || out != "" || !strings.Contains(errOut, "--shell") {
		t.Fatalf("tcsh: code %d\nstdout:%s\nstderr:%s", code, out, errOut)
	}
}
