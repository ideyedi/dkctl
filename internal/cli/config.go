// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
)

// configSubcommands is filled by files that add `dkctl config ...` children.
var configSubcommands []func(*App) *cobra.Command

func init() {
	register(newConfigCmd)
	configSubcommands = append(configSubcommands, newConfigPathCmd)
}

func newConfigCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "표준 설정 동기화와 적용 관리",
	}
	for _, f := range configSubcommands {
		cmd.AddCommand(f(app))
	}
	return cmd
}

func newConfigPathCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "dkctl이 쓰는 경로를 출력합니다",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			// Read-only: no recovery, so the paths print even when the
			// home is broken. The kubeconfig command-path warning (6.1.3,
			// every `config *` command) goes to stderr.
			stdCommandPathWarning(p, app.ErrOut)
			rows := [][2]string{
				{"home", p.Root},
				{"config", p.UserConfig()},
				{"kubeconfig", p.Kubeconfig()},
				{"k9s", p.K9sDir()},
				{"overrides", p.OverridesK9sDir()},
				{"standard", p.StandardCurrent()},
				{"cache", p.CacheDir()},
				{"bin", p.BinDir()},
				{"logs", p.LogsK9sDir()},
			}
			for _, r := range rows {
				fmt.Fprintf(app.Out, "%-11s %s\n", r[0]+":", r[1])
			}
			return nil
		},
	}
}

// stdCommandPathWarning writes the 6.1.3 warning when the dkctl kubeconfig
// records another executable than the running one. It only reads the
// kubeconfig.
func stdCommandPathWarning(p home.Paths, w io.Writer) {
	exe, err := kubeconfig.ExecutableFunc()
	if err != nil {
		return
	}
	if recorded, mismatch := kubeconfig.CommandPathMismatch(p.Kubeconfig(), exe); mismatch {
		fmt.Fprintln(w, kubeconfig.CommandPathWarning(recorded, exe))
	}
}
