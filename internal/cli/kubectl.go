// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/kubectlx"
)

func init() { register(newKubectlCmd) }

// newKubectlCmd is a placeholder for help and completion listings. Plain
// "dkctl kubectl ..." is handled by the early dispatch in main(); this
// command only runs when dkctl global flags precede it
// ("dkctl --home X kubectl ...").
func newKubectlCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:                "kubectl [kubectl 인자...]",
		Short:              "내장 kubectl (upstream과 동일하게 동작)",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			g, rest, err := StripGlobalFlags(args)
			if err != nil {
				return err
			}
			if err := app.applyStripped(g); err != nil {
				return err
			}
			os.Exit(kubectlx.Run(rest, kubectlx.Options{}))
			return nil
		},
	}
}
