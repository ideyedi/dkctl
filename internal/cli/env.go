// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/kubectlx"
)

func init() { register(newEnvCmd) }

// envSpec is what `dkctl env` exports.
type envSpec struct {
	Kubeconfig string // KUBECONFIG chain (native paths and separator)
	BinDir     string // directory put at the front of PATH (native)
	GOOS       string
}

// envShellHint is appended to shell detection and selection errors.
const envShellHint = "--shell bash|zsh|fish|powershell을 지정하세요"

// defaultShell picks the output syntax from the OS and $SHELL. POSIX sh
// family shells use the bash syntax, which is POSIX. Any other shell
// (tcsh, csh, nu, ...) is an error rather than output it cannot evaluate.
func defaultShell(goos string) (string, error) {
	if goos == "windows" {
		return "powershell", nil
	}
	sh := os.Getenv("SHELL")
	switch filepath.Base(sh) {
	case "zsh":
		return "zsh", nil
	case "fish":
		return "fish", nil
	case "pwsh", "powershell":
		return "powershell", nil
	case "bash", "sh", "dash", "ash", "ksh", "mksh":
		return "bash", nil
	}
	if sh == "" {
		return "bash", nil
	}
	return "", Exit(1, fmt.Errorf("지원하지 않는 셸 %q입니다($SHELL). %s", filepath.Base(sh), envShellHint))
}

// posixQuote single-quotes s for bash/zsh; an embedded quote is written
// as quote, backslash, quote, quote.
func posixQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// fishQuote single-quotes s for fish (\ -> \\, ' -> \').
func fishQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return "'" + s + "'"
}

// psQuote single-quotes s for PowerShell; an embedded quote is doubled.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// msysPath converts a Windows path (C:\Users\x) to the MSYS/Git Bash form
// (/c/Users/x).
func msysPath(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	if len(p) >= 2 && p[1] == ':' {
		drive := strings.ToLower(p[:1])
		p = "/" + drive + p[2:]
	}
	return p
}

// renderEnv renders the export statements for shell in the literal forms
// of spec 5.5.3. The output does not depend on the current PATH, so it can
// be pasted into a shell rc file as is. Every statement is a single line:
// 'dkctl env | Invoke-Expression' runs each line separately.
func renderEnv(shell string, s envSpec) (string, error) {
	var b strings.Builder
	switch shell {
	case "bash", "zsh":
		bin := s.BinDir
		if s.GOOS == "windows" {
			// Git Bash/MSYS: KUBECONFIG stays native (read by native
			// programs), only PATH uses the POSIX form.
			bin = msysPath(bin)
		}
		fmt.Fprintf(&b, "export KUBECONFIG=%s\n", posixQuote(s.Kubeconfig))
		fmt.Fprintf(&b, "export PATH=%s:\"$PATH\"\n", posixQuote(bin))
	case "fish":
		fmt.Fprintf(&b, "set -gx KUBECONFIG %s\n", fishQuote(s.Kubeconfig))
		fmt.Fprintf(&b, "set -gx PATH %s $PATH\n", fishQuote(s.BinDir))
	case "powershell", "pwsh":
		fmt.Fprintf(&b, "$env:KUBECONFIG = %s\n", psQuote(s.Kubeconfig))
		// Spec 5.5.3 spells the variable $env:Path, which is what Windows
		// uses (its environment provider is case-insensitive). pwsh on
		// macOS and Linux is case-sensitive: there only $env:PATH is the
		// PATH variable ($env:Path would be a separate, empty variable and
		// the statement would not change PATH), so it is spelled PATH.
		pathVar := "$env:PATH"
		if s.GOOS == "windows" {
			pathVar = "$env:Path"
		}
		fmt.Fprintf(&b, "%s = %s + [IO.Path]::PathSeparator + %s\n", pathVar, psQuote(s.BinDir), pathVar)
	case "cmd":
		return "", Exit(1, fmt.Errorf("cmd.exe는 지원하지 않습니다. PowerShell에서 'dkctl env | Invoke-Expression'을 쓰세요"))
	default:
		return "", Exit(1, fmt.Errorf("지원하지 않는 셸 %q입니다. %s", shell, envShellHint))
	}
	return b.String(), nil
}

func newEnvCmd(app *App) *cobra.Command {
	var shell string
	cmd := &cobra.Command{
		Use:   "env",
		Short: "KUBECONFIG 체인과 PATH 설정 구문을 출력합니다",
		Long: `dkctl kubeconfig를 맨 앞에 둔 KUBECONFIG 체인과 ~/.dkctl/bin을 PATH 앞에 추가하는 구문을 출력합니다.

셸은 Windows에서 PowerShell, 그 밖에는 $SHELL로 정합니다.

출력은 현재 PATH와 상관없이 항상 같습니다. PATH 줄은 ~/.dkctl/bin을 PATH 맨 앞에 추가하므로,
같은 셸에서 여러 번 적용하면 PATH에 같은 항목이 중복으로 들어갑니다(동작에는 영향이 없습니다).`,
		Example: `  # bash/zsh (~/.bashrc, ~/.zshrc)
  eval "$(dkctl env)"

  # fish (~/.config/fish/config.fish)
  dkctl env --shell fish | source

  # PowerShell ($PROFILE)
  dkctl env | Invoke-Expression`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if shell == "" {
				var err error
				if shell, err = defaultShell(runtime.GOOS); err != nil {
					return err
				}
			}
			p, err := app.Paths()
			if err != nil {
				return err
			}
			if err := kubectlx.EnsureKubeconfig(p); err != nil {
				return err
			}
			existing := os.Getenv("KUBECONFIG")
			spec := envSpec{
				Kubeconfig: kubectlx.ChainValue(p, existing),
				BinDir:     p.BinDir(),
				GOOS:       runtime.GOOS,
			}
			out, err := renderEnv(shell, spec)
			if err != nil {
				return err
			}
			fmt.Fprint(app.Out, out)
			return nil
		},
	}
	cmd.Flags().StringVar(&shell, "shell", "", "셸 종류: bash|zsh|fish|powershell (기본값: OS/$SHELL 기준)")
	return cmd
}
