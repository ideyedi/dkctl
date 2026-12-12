// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/eksauth"
)

// ClusterCacheTargetsFunc maps a dkctl cluster name to the token and
// credential caches of its ro/rw users. It is wired by the standard
// configuration (catalog) code; nil means --cluster is unavailable.
var ClusterCacheTargetsFunc func(app *App, cluster string) ([]eksauth.CacheTarget, error)

func init() { register(newCacheCmd) }

func newCacheCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cache",
		Short: "토큰과 자격증명 캐시 관리",
	}
	var cluster string
	clearCmd := &cobra.Command{
		Use:   "clear [--cluster NAME]",
		Short: "토큰과 자격증명 캐시를 삭제합니다",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			if cluster == "" {
				if err := eksauth.ClearAll(p); err != nil {
					return err
				}
				fmt.Fprintf(app.Out, "캐시를 모두 삭제했습니다: %s\n", p.CacheDir())
				return nil
			}
			if ClusterCacheTargetsFunc == nil {
				return Exit(1, fmt.Errorf("--cluster를 쓰려면 표준 설정이 필요합니다. 'dkctl config sync'를 실행하세요"))
			}
			targets, err := ClusterCacheTargetsFunc(app, cluster)
			if err != nil {
				return Exit(1, err)
			}
			n, err := eksauth.ClearTargets(p, targets)
			if err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "클러스터 '%s'의 캐시 파일 %d개를 삭제했습니다.\n", cluster, n)
			return nil
		},
	}
	clearCmd.Flags().StringVar(&cluster, "cluster", "", "이 클러스터의 ro/rw 프로필 캐시만 삭제")
	cmd.AddCommand(clearCmd)
	return cmd
}
