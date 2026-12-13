// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/standard"
	"github.com/ideyedi/dkctl/internal/tui"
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
		Use:   "sync",
		Short: "표준 설정 저장소를 받아 검증하고 kubeconfig와 k9s 설정에 적용합니다",
		Long: `표준 설정 저장소를 받아 검증한 뒤 ~/.dkctl/standard/current로 교체하고 적용합니다.

--ref와 --repo는 성공하면 ~/.dkctl/config.yaml에 고정값으로 저장됩니다.
--unpin은 고정을 해제하고 빌드 기본 저장소와 stable ref를 씁니다.
--dry-run은 검증과 변경 요약만 출력하고 아무것도 바꾸지 않습니다.
로컬 저장소는 커밋된 내용만 받습니다(작업 트리의 커밋하지 않은 변경은 검사하지 않습니다).

종료 코드: 10 네트워크, 11 인증, 12 ref 없음, 13 검증 실패, 14 서명 검증 실패, 2 저장소 미지정, 1 기타`,
		Example: `  dkctl config sync                                 # 고정값(없으면 기본 저장소의 stable)으로 동기화
  dkctl config sync --ref v1.4.0                    # 태그로 고정하고 동기화
  dkctl config sync --repo ~/dkctl-config           # 로컬 사본(오프라인 번들)으로 동기화하고 고정
  dkctl config sync --repo . --ref main --dry-run   # 배포 전 점검: 검증과 변경 요약만 출력
  dkctl config sync --unpin                         # 고정 해제`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if opts.Unpin && (opts.Repo != "" || opts.Ref != "") {
				return Exit(1, errors.New("--unpin은 --repo, --ref와 함께 쓸 수 없습니다"))
			}
			p, err := app.Paths()
			if err != nil {
				return err
			}
			// Recovery and the kubeconfig command-path warning, as every
			// `config *` command (6.1.3); a successful sync rewrites the
			// recorded path.
			interactivePreamble(p, app.ErrOut, false)
			opts.Stdout, opts.Stderr = app.Out, app.ErrOut
			// Ctrl-C and SIGTERM cancel git and let Sync remove its staging
			// directory and report the kept configuration.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			_, err = standard.Sync(ctx, p, opts)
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
	var k9sDir string
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "현재 표준 설정으로 kubeconfig와 k9s 설정을 다시 만듭니다(네트워크 사용 안 함)",
		Long: `~/.dkctl/standard/current로 dkctl kubeconfig와 k9s 설정 디렉터리를 다시 만듭니다. 네트워크는 쓰지 않습니다.

~/.dkctl/overrides/k9s의 개인 설정을 고친 뒤에도 실행해야 반영됩니다.
--k9s-dir은 'dkctl tui --dkctl-k9s-dir'로 쓰는 다른 k9s 설정 디렉터리를 다시 만듭니다
(sync와 apply는 기본적으로 ~/.dkctl/k9s만 갱신합니다).`,
		Example: `  dkctl config apply                       # kubeconfig와 ~/.dkctl/k9s를 다시 만듦
  dkctl config apply --k9s-dir ~/k9s-alt   # tui --dkctl-k9s-dir ~/k9s-alt로 쓰는 디렉터리도 갱신`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			recoverStandard(p, app.ErrOut)
			opts := standard.ApplyOptions{Stderr: app.ErrOut}
			if k9sDir != "" {
				// The same directory rules as 'dkctl tui --dkctl-k9s-dir':
				// no k9s default dir, no user K9S_CONFIG_DIR, no broad dir,
				// nothing dkctl keeps in its home.
				dir, err := tui.ResolveK9sDir(p, "--k9s-dir", k9sDir)
				if err != nil {
					return Exit(1, err)
				}
				if dir != filepath.Clean(p.K9sDir()) {
					if w := tui.UnmanagedK9sDirWarning(dir); w != "" {
						fmt.Fprintln(app.ErrOut, w)
					}
					opts.K9sDir = dir
				}
			}
			res, err := standard.Apply(p, opts)
			if err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "표준 설정 적용 완료: 클러스터 %d개\n  kubeconfig: %s\n  k9s:        %s\n", res.Clusters, res.Kubeconfig, res.K9sDir)
			return nil
		},
	}
	cmd.Flags().StringVar(&k9sDir, "k9s-dir", "", "다시 만들 k9s 설정 디렉터리(기본 ~/.dkctl/k9s)")
	return cmd
}

func newConfigStatusCmd(app *App) *cobra.Command {
	var checkRemote bool
	cmd := &cobra.Command{
		Use:   "status",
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
			stdPrintStatus(app.Out, p, st)
			return nil
		},
	}
	cmd.Flags().BoolVar(&checkRemote, "check-remote", false, "git ls-remote로 원격 최신 커밋과 비교")
	return cmd
}

// stdStatusLabelWidth is the label column of `config status` (labels are
// ASCII, so byte width is display width).
const stdStatusLabelWidth = 13

// stdPrintStatus writes `config status` (6.2.4). Labels are the state.json
// field names; the pin and remote values keep the spec's wording
// ("고정됨 (해제: dkctl config sync --unpin)", "최신", "뒤처짐", "원격 확인 불가").
func stdPrintStatus(w io.Writer, p home.Paths, st *standard.Status) {
	row := func(label, format string, a ...any) {
		fmt.Fprintf(w, "%-*s%s\n", stdStatusLabelWidth, label+":", fmt.Sprintf(format, a...))
	}
	if !st.Synced {
		fmt.Fprintln(w, "표준 설정: 동기화 안 됨 ('dkctl config sync'를 실행하세요)")
		if st.Pinned {
			row("pinned", "%s", stdPinnedValue(st))
		}
		return
	}
	row("repo", "%s", st.Repo)
	row("ref", "%s", st.Ref)
	row("commit", "%s", st.Commit)
	row("syncedAt", "%s (%s)", st.SyncedAt.Local().Format(time.RFC3339), stdAge(st.AgeDays))
	if st.AppliedAt.IsZero() {
		row("appliedAt", "-")
	} else {
		row("appliedAt", "%s", st.AppliedAt.Local().Format(time.RFC3339))
	}
	if st.CurrentErr != nil {
		row("clusters", "확인 불가 - 설치된 표준 설정을 읽을 수 없습니다: %v ('dkctl config sync'로 다시 동기화하세요)", st.CurrentErr)
	} else {
		row("clusters", "%d", st.Clusters)
	}
	row("k9sFiles", "%d", st.ManagedFiles)
	if st.OverridesUsed {
		row("overrides", "사용 중 (%s)", p.OverridesK9sDir())
	} else {
		row("overrides", "없음")
	}
	if st.Pinned {
		row("pinned", "%s", stdPinnedValue(st))
	}
	switch st.Remote {
	case standard.RemoteLatest:
		row("remote", "최신")
	case standard.RemoteBehind:
		row("remote", "뒤처짐 (원격 %s)", short(st.RemoteCommit))
	case standard.RemoteUnknown:
		if st.RemoteReason != "" {
			row("remote", "원격 확인 불가 (%s)", st.RemoteReason)
		} else {
			row("remote", "원격 확인 불가")
		}
	}
}

// stdAge renders the days since the last sync.
func stdAge(days int) string {
	if days <= 0 {
		return "오늘"
	}
	return fmt.Sprintf("%d일 전", days)
}

// stdPinnedValue describes the config.yaml pin of `config status`.
func stdPinnedValue(st *standard.Status) string {
	repo, ref := st.PinnedRepo, st.PinnedRef
	if repo == "" {
		repo = "(기본값)"
	}
	if ref == "" {
		ref = "(기본값)"
	}
	return fmt.Sprintf("고정됨 (해제: dkctl config sync --unpin): repo=%s ref=%s", repo, ref)
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// The tui hook has no writer argument; tests replace these.
var (
	stdTUIStderr   io.Writer = os.Stderr
	stdTUILockWait           = standard.DefaultLockWait
)

// autoApplyForTUI implements 6.3 step 2 and the tui preamble: recovery,
// stale notice, command-path check, then `config apply` under the standard
// lock when the standard is synced but the k9s directory is missing. An
// existing directory that is older than the overrides or (for
// --dkctl-k9s-dir) the last sync/apply gets a notice instead.
func autoApplyForTUI(p home.Paths, k9sDir string) (bool, error) {
	stderr := stdTUIStderr
	interactivePreamble(p, stderr, true)
	st, err := standard.LoadState(p)
	if err != nil {
		if errors.Is(err, standard.ErrNotSynced) {
			return false, nil
		}
		return false, err
	}
	if _, err := os.Stat(k9sDir); err == nil {
		for _, n := range standard.K9sStaleNotices(p, k9sDir, st) {
			fmt.Fprintln(stderr, n)
		}
		return true, nil
	}
	l, err := standard.LockNotify(p, stdTUILockWait, stderr)
	if err != nil {
		return true, standard.LockError(err)
	}
	defer l.Unlock()
	opts := standard.ApplyOptions{Locked: true, Stderr: stderr}
	if k9sDir != p.K9sDir() {
		opts.K9sDir = k9sDir
	}
	_, err = standard.Apply(p, opts)
	return true, err
}
