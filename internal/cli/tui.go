// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/tui"
)

func init() { register(newTUICmd) }

// tuiAutoApply is set by the standard-config wiring (6.3 step 2).
var tuiAutoApply func(p home.Paths, k9sDir string) (bool, error)

func newTUICmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "tui [k9s 인자...]",
		Short: "k9s(포크)를 실행합니다. 인자는 모두 k9s로 넘어갑니다",
		Long: `k9s 포크를 전용 설정 디렉터리(~/.dkctl/k9s)와 dkctl kubeconfig로 실행합니다.

dkctl 전용 플래그:
  --dkctl-k9s-dir <dir>   다른 k9s 설정 디렉터리를 씁니다(K9S_CONFIG_DIR).

예: dkctl tui -c pods, dkctl tui --context <cluster>-ro, dkctl tui info`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			g, rest, err := StripGlobalFlags(args)
			if err != nil {
				return err
			}
			if err := app.applyStripped(g); err != nil {
				return err
			}
			p, err := app.Paths()
			if err != nil {
				return err
			}
			hooks := tui.Hooks{
				EffectiveContext: effectiveContext,
				PreAuth: func(p home.Paths, k9sArgs []string, name string) error {
					return preAuth(p, app.ErrOut, chainFiles(p, k9sArgs), name)
				},
				AutoApply: tuiAutoApply,
			}
			hooks.Stderr = app.ErrOut
			code := tui.Run(p, rest, hooks)
			if code != 0 {
				os.Exit(code)
			}
			return nil
		},
	}
}
