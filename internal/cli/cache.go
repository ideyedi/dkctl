// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"errors"
	"fmt"
	"strings"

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
			if cmd.Flags().Changed("cluster") && strings.TrimSpace(cluster) == "" {
				return Exit(1, errors.New("--cluster 값이 비어 있습니다. 클러스터 이름을 지정하세요(목록: dkctl clusters). 캐시를 모두 지우려면 --cluster 없이 실행하세요"))
			}
			cluster = strings.TrimSpace(cluster)
			p, err := app.Paths()
			if err != nil {
				return err
			}
			if cluster == "" {
				r, err := eksauth.ClearAllResult(p)
				if err != nil {
					return Exit(1, err)
				}
				fmt.Fprintf(app.Out, "캐시를 모두 삭제했습니다: %s\n", p.CacheDir())
				reportCacheLinks(app, r.Links)
				return nil
			}
			if ClusterCacheTargetsFunc == nil {
				return Exit(1, fmt.Errorf("--cluster를 쓰려면 표준 설정이 필요합니다. 'dkctl config sync'를 실행하세요"))
			}
			targets, err := ClusterCacheTargetsFunc(app, cluster)
			if err != nil {
				return Exit(1, err)
			}
			r, err := eksauth.ClearTargetsResult(p, targets)
			reportCacheLinks(app, r.Links)
			if err != nil {
				return Exit(1, err)
			}
			if r.Files == 0 {
				fmt.Fprintf(app.Out, "클러스터 '%s'에 삭제할 캐시 파일이 없습니다.\n", cluster)
				return nil
			}
			fmt.Fprintf(app.Out, "클러스터 '%s'의 캐시 파일 %d개를 삭제했습니다.\n", cluster, r.Files)
			return nil
		},
	}
	clearCmd.Flags().StringVar(&cluster, "cluster", "", "이 클러스터의 ro/rw 프로필 캐시만 삭제")
	cmd.AddCommand(clearCmd)
	return cmd
}

// reportCacheLinks warns about symlinks that were found (and removed as
// links) where cache files belong. They are not counted as removed cache
// files: their targets, outside the cache, were left as they are.
func reportCacheLinks(app *App, links []string) {
	if len(links) == 0 {
		return
	}
	fmt.Fprintf(app.ErrOut, "경고: 캐시 파일 자리에 있던 심볼릭 링크 %d개를 지웠습니다. 링크 대상은 지우지 않았으니 직접 확인하세요:\n", len(links))
	for _, l := range links {
		fmt.Fprintf(app.ErrOut, "  %s\n", l)
	}
}
