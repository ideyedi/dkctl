// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"fmt"

	"github.com/spf13/cobra"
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
		Short: "표준 설정 동기화와 적용",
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
			interactivePreamble(p, app.ErrOut, false)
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
