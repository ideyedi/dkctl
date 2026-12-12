// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/shim"
)

func init() { register(newShimCmd) }

func newShimCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "shim",
		Short: "~/.dkctl/bin/kubectl shim 관리",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "install",
		Short: "kubectl shim을 만들거나 다시 만듭니다",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			path, err := shim.Install(p)
			if err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "kubectl shim 설치: %s\n", path)
			fmt.Fprintf(app.Out, "PATH에 %s를 추가하려면 'dkctl env' 출력을 셸 설정에 넣으세요.\n", p.BinDir())
			return nil
		},
	}, &cobra.Command{
		Use:   "uninstall",
		Short: "kubectl shim을 삭제합니다",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			if err := shim.Uninstall(p); err != nil {
				return err
			}
			fmt.Fprintln(app.Out, "kubectl shim을 삭제했습니다.")
			return nil
		},
	})
	return cmd
}
