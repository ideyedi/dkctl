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
	BinDir     string // directory prepended to PATH (native)
	GOOS       string
}

func defaultShell(goos string) string {
	if goos == "windows" {
		return "powershell"
	}
	switch filepath.Base(os.Getenv("SHELL")) {
	case "zsh":
		return "zsh"
	case "fish":
		return "fish"
	}
	return "bash"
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

// renderEnv renders the export statements for shell.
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
		fmt.Fprintf(&b, "$env:Path = %s + [IO.Path]::PathSeparator + $env:Path\n", psQuote(s.BinDir))
	case "cmd":
		return "", Exit(1, fmt.Errorf("cmd.exe는 지원하지 않습니다. PowerShell에서 'dkctl env | Invoke-Expression'을 쓰세요"))
	default:
		return "", Exit(1, fmt.Errorf("지원하지 않는 셸 %q (bash|zsh|fish|powershell)", shell))
	}
	return b.String(), nil
}

func newEnvCmd(app *App) *cobra.Command {
	var shell string
	cmd := &cobra.Command{
		Use:   "env",
		Short: "KUBECONFIG 체인과 PATH 설정 구문을 출력합니다",
		Long: `dkctl kubeconfig를 맨 앞에 둔 KUBECONFIG 체인과 ~/.dkctl/bin을 PATH 앞에 추가하는 구문을 출력합니다.

  bash/zsh:    eval "$(dkctl env)"
  fish:        dkctl env --shell fish | source
  PowerShell:  dkctl env | Invoke-Expression`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			if err := kubectlx.EnsureKubeconfig(p); err != nil {
				return err
			}
			if shell == "" {
				shell = defaultShell(runtime.GOOS)
			}
			existing := os.Getenv("KUBECONFIG")
			out, err := renderEnv(shell, envSpec{
				Kubeconfig: kubectlx.ChainValue(p, existing),
				BinDir:     p.BinDir(),
				GOOS:       runtime.GOOS,
			})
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
