// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/standard"
)

func init() {
	configSubcommands = append(configSubcommands, newConfigSyncCmd, newConfigApplyCmd, newConfigStatusCmd)
	tuiAutoApply = autoApplyForTUI
	StandardCommitFunc = func(app *App) string {
		p, err := app.Paths()
		if err != nil {
			return ""
		}
		st, err := standard.LoadState(p)
		if err != nil {
			return ""
		}
		return st.Commit
	}
}

func newConfigSyncCmd(app *App) *cobra.Command {
	var opts standard.SyncOptions
	cmd := &cobra.Command{
		Use:   "sync [--ref REF] [--repo URL] [--unpin] [--dry-run]",
		Short: "표준 설정 저장소를 받아 검증하고 kubeconfig와 k9s 설정에 적용합니다",
		Long: `표준 설정 저장소를 받아 검증한 뒤 ~/.dkctl/standard/current로 교체하고 적용합니다.

--ref와 --repo는 성공하면 ~/.dkctl/config.yaml에 고정값으로 저장됩니다.
--unpin은 고정을 해제하고 빌드 기본 저장소와 stable ref를 씁니다.
--dry-run은 검증과 변경 요약만 출력하고 아무것도 바꾸지 않습니다.

종료 코드: 10 네트워크, 11 인증, 12 ref 없음, 13 검증 실패, 14 서명 검증 실패, 2 저장소 미지정, 1 기타`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if opts.Unpin && (opts.Repo != "" || opts.Ref != "") {
				return Exit(1, errors.New("--unpin은 --repo, --ref와 함께 쓸 수 없습니다"))
			}
			p, err := app.Paths()
			if err != nil {
				return err
			}
			interactivePreamble(p, app.ErrOut, false)
			opts.Stdout, opts.Stderr = app.Out, app.ErrOut
			_, err = standard.Sync(cmd.Context(), p, opts)
			return err
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.Ref, "ref", "", "브랜치, 태그 또는 전체 커밋 SHA(40/64자리)")
	f.StringVar(&opts.Repo, "repo", "", "표준 설정 저장소 URL 또는 로컬 경로")
	f.BoolVar(&opts.Unpin, "unpin", false, "저장된 repo/ref 고정을 해제")
	f.BoolVar(&opts.DryRun, "dry-run", false, "검증과 변경 요약만 출력")
	return cmd
}

func newConfigApplyCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "apply",
		Short: "현재 표준 설정으로 kubeconfig와 k9s 설정을 다시 만듭니다(네트워크 사용 안 함)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			interactivePreamble(p, app.ErrOut, false)
			res, err := standard.Apply(p, standard.ApplyOptions{Stderr: app.ErrOut})
			if err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "표준 설정 적용 완료: 클러스터 %d개\n  kubeconfig: %s\n  k9s:        %s\n", res.Clusters, res.Kubeconfig, res.K9sDir)
			return nil
		},
	}
}

func newConfigStatusCmd(app *App) *cobra.Command {
	var checkRemote bool
	cmd := &cobra.Command{
		Use:   "status [--check-remote]",
		Short: "표준 설정 동기화 상태를 출력합니다",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			interactivePreamble(p, app.ErrOut, false)
			st, err := standard.StatusInfo(cmd.Context(), p, checkRemote)
			if err != nil {
				return err
			}
			w := app.Out
			if !st.Synced {
				fmt.Fprintln(w, "표준 설정: 동기화 안 됨 ('dkctl config sync'를 실행하세요)")
				return nil
			}
			fmt.Fprintf(w, "repo:        %s\n", st.Repo)
			fmt.Fprintf(w, "ref:         %s\n", st.Ref)
			fmt.Fprintf(w, "commit:      %s\n", st.Commit)
			fmt.Fprintf(w, "syncedAt:    %s (%d일 전)\n", st.SyncedAt.Local().Format(time.RFC3339), st.AgeDays)
			if st.AppliedAt.IsZero() {
				fmt.Fprintln(w, "appliedAt:   -")
			} else {
				fmt.Fprintf(w, "appliedAt:   %s\n", st.AppliedAt.Local().Format(time.RFC3339))
			}
			fmt.Fprintf(w, "clusters:    %d\n", st.Clusters)
			fmt.Fprintf(w, "k9s 관리 파일: %d\n", st.ManagedFiles)
			if st.OverridesUsed {
				fmt.Fprintf(w, "overrides:   사용 중 (%s)\n", p.OverridesK9sDir())
			} else {
				fmt.Fprintln(w, "overrides:   없음")
			}
			if st.Pinned {
				fmt.Fprintln(w, "고정됨 (해제: dkctl config sync --unpin)")
			}
			switch st.Remote {
			case standard.RemoteLatest:
				fmt.Fprintln(w, "원격:        최신")
			case standard.RemoteBehind:
				fmt.Fprintf(w, "원격:        뒤처짐 (원격 %s)\n", short(st.RemoteCommit))
			case standard.RemoteUnknown:
				fmt.Fprintln(w, "원격:        원격 확인 불가")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&checkRemote, "check-remote", false, "git ls-remote로 원격 최신 커밋과 비교")
	return cmd
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// autoApplyForTUI implements 6.3 step 2 and the tui preamble: recovery,
// stale notice, command-path check, then `config apply` under the standard
// lock when the standard is synced but the k9s directory is missing.
func autoApplyForTUI(p home.Paths, k9sDir string) (bool, error) {
	interactivePreamble(p, os.Stderr, true)
	if _, err := standard.LoadState(p); err != nil {
		if errors.Is(err, standard.ErrNotSynced) {
			return false, nil
		}
		return false, err
	}
	if _, err := os.Stat(k9sDir); err == nil {
		return true, nil
	}
	l, err := standard.Lock(p, standard.DefaultLockWait)
	if err != nil {
		return true, err
	}
	defer l.Unlock()
	opts := standard.ApplyOptions{Locked: true, Stderr: os.Stderr}
	if k9sDir != p.K9sDir() {
		opts.K9sDir = k9sDir
	}
	_, err = standard.Apply(p, opts)
	return true, err
}
