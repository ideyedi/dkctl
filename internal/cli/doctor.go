// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/awsprof"
	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/eksauth"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/shim"
	"github.com/ideyedi/dkctl/internal/standard"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

func init() { register(newDoctorCmd) }

type checkLevel string

const (
	levelOK   checkLevel = "OK"
	levelInfo checkLevel = "INFO"
	levelWarn checkLevel = "WARN"
	levelFail checkLevel = "FAIL"
)

type checkResult struct {
	Level checkLevel
	Name  string
	Msg   string
	Fix   string
}

// doctorEnv holds what the checks read; fields are replaceable in tests.
type doctorEnv struct {
	p        home.Paths
	goos     string
	getenv   func(string) string
	lookPath func(string) (string, error)
	exe      func() (string, error)
	now      time.Time
}

func newDoctorCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "dkctl 실행 환경을 진단합니다(FAIL이 있으면 종료 코드 1)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			// Recovery notices and the command-path warning go to stderr
			// (6.2.6, 6.1.3); check 5 also reports the mismatch on stdout.
			interactivePreamble(p, app.ErrOut, false)
			env := doctorEnv{p: p, goos: runtime.GOOS, getenv: os.Getenv, lookPath: exec.LookPath, exe: kubeconfig.ExecutableFunc, now: time.Now()}
			results := runDoctor(cmd, env)
			fails := printDoctor(app.Out, results)
			if fails > 0 {
				return Exit(1, nil)
			}
			return nil
		},
	}
}

func printDoctor(w io.Writer, results []checkResult) int {
	fails := 0
	for _, r := range results {
		fmt.Fprintf(w, "[%-4s] %s: %s\n", r.Level, r.Name, r.Msg)
		if r.Fix != "" && r.Level != levelOK {
			fmt.Fprintf(w, "       → %s\n", r.Fix)
		}
		if r.Level == levelFail {
			fails++
		}
	}
	return fails
}

func runDoctor(cmd *cobra.Command, e doctorEnv) []checkResult {
	var out []checkResult
	add := func(l checkLevel, name, msg, fix string) {
		out = append(out, checkResult{Level: l, Name: name, Msg: msg, Fix: fix})
	}
	p := e.p

	// 1. dkctl home writable.
	if err := checkWritable(p.Root); err != nil {
		add(levelFail, "dkctl 홈", err.Error(), "다른 위치를 쓰려면 --home 또는 DKCTL_HOME을 지정하세요")
	} else {
		add(levelOK, "dkctl 홈", p.Root+" 쓰기 가능", "")
	}

	// 2. git.
	if _, err := e.lookPath("git"); err != nil {
		add(levelWarn, "git", "git을 찾을 수 없습니다. 'dkctl config sync'를 쓸 수 없습니다", "git을 설치하세요: https://git-scm.com/downloads")
	} else {
		ver, verify, err := standard.GitVersionOK(cmd.Context())
		switch {
		case err != nil && verify:
			add(levelFail, "git", err.Error(), "git 2.34 이상으로 업데이트하세요")
		case err != nil:
			add(levelWarn, "git", err.Error(), "")
		default:
			msg := strings.TrimSpace(ver)
			if verify {
				msg += " (표준 설정 서명 검증 켜짐)"
			} else {
				msg += " (이 빌드는 표준 설정 서명 검증이 꺼져 있습니다)"
			}
			add(levelOK, "git", msg, "")
		}
	}

	// Standard + user config (used by several checks).
	ld, ldErr := standard.LoadCurrent(p)
	uc, ucErr := userconfig.LoadFrom(p)
	if ucErr != nil {
		add(levelFail, "사용자 설정", ucErr.Error(), p.UserConfig()+"를 고치세요")
	}

	// 3. aws CLI when an SSO profile is used.
	set, setErr := awsprof.LoadDefault()
	if ldErr == nil && ucErr == nil && setErr == nil {
		if needsSSO(ld.Catalog, uc, set) {
			if _, err := e.lookPath("aws"); err != nil {
				add(levelWarn, "aws CLI", "SSO 프로필을 쓰는데 aws CLI가 없습니다", awsInstallHint)
			} else {
				add(levelOK, "aws CLI", "있음", "")
			}
		}
	}

	// 4. standard sync and age.
	switch {
	case errors.Is(ldErr, standard.ErrNotSynced):
		add(levelWarn, "표준 설정", "동기화 안 됨", "'dkctl config sync'를 실행하세요")
	case ldErr != nil:
		add(levelFail, "표준 설정", ldErr.Error(), "'dkctl config sync'를 다시 실행하세요")
	default:
		days := int(e.now.Sub(ld.State.SyncedAt).Hours() / 24)
		msg := fmt.Sprintf("%s @ %s, %d일 전 동기화, 클러스터 %d개", ld.State.Ref, short(ld.State.Commit), days, len(ld.Catalog.Clusters))
		if days > 7 {
			add(levelWarn, "표준 설정", msg, "'dkctl config sync'를 권장합니다")
		} else {
			add(levelOK, "표준 설정", msg, "")
		}
	}

	// 5. kubeconfig exec command path.
	if exe, err := e.exe(); err == nil {
		recorded, err := kubeconfig.ReadExecCommand(p.Kubeconfig())
		switch {
		case err != nil || recorded == "":
			add(levelInfo, "kubeconfig exec 경로", "dkctl 컨텍스트 없음", "")
		case filepath.Clean(recorded) != filepath.Clean(exe):
			add(levelWarn, "kubeconfig exec 경로", fmt.Sprintf("kubeconfig는 %s를 실행하지만 현재 실행 파일은 %s입니다", recorded, exe), "'dkctl config apply'를 실행하세요")
		default:
			add(levelOK, "kubeconfig exec 경로", exe, "")
		}
	}

	// 6. shim.
	if fresh, err := shim.IsFresh(p); err != nil || !fresh {
		msg := "오래됨"
		if _, lerr := os.Lstat(p.ShimPath()); lerr != nil {
			msg = "없음"
		}
		add(levelWarn, "kubectl shim", fmt.Sprintf("%s (%s)", msg, p.ShimPath()), "'dkctl shim install'을 실행하세요")
	} else {
		add(levelOK, "kubectl shim", p.ShimPath(), "")
	}

	// 7. AWS profiles required by the catalog; 13. ro == rw after overrides.
	if ldErr == nil && ucErr == nil {
		rows, err := requiredProfiles(ld.Catalog, uc)
		switch {
		case err != nil:
			add(levelFail, "AWS 프로필", err.Error(), "")
		default:
			var missing, broken []string
			for _, r := range rows {
				if !r.Exists {
					missing = append(missing, r.Profile)
				} else if r.Problem != "" {
					broken = append(broken, r.Profile+": "+r.Problem)
				}
			}
			if len(missing)+len(broken) > 0 {
				add(levelFail, "AWS 프로필", strings.Join(append(missingMsg(missing), broken...), "; "), "'dkctl auth profiles --example'로 예시를 확인하고 ~/.aws/config에 추가하세요")
			} else {
				add(levelOK, "AWS 프로필", fmt.Sprintf("%d개 모두 있음", len(rows)), "")
			}
		}
		for _, c := range ld.Catalog.Clusters {
			if rp, err := resolvedProfiles(uc, c); err == nil {
				if msg, same := userconfig.SameProfileWarning(c.Name, rp); same {
					add(levelWarn, "ro/rw 프로필", msg, p.UserConfig()+"의 profiles를 확인하세요")
				}
			}
		}
	}

	// 8. context name collisions with the user's kubeconfig.
	if ldErr == nil {
		userNames, err := kubeconfig.ContextNames(standard.UserKubeconfigFiles(p))
		if err == nil {
			var clash []string
			for _, c := range ld.Catalog.Clusters {
				for _, m := range []catalog.Mode{catalog.RO, catalog.RW} {
					if m == catalog.RW && !c.HasRW() {
						continue
					}
					if n := kubeconfig.ContextName(c.Name, m); userNames[n] {
						clash = append(clash, n)
					}
				}
			}
			if len(clash) > 0 {
				add(levelWarn, "컨텍스트 이름", "사용자 kubeconfig와 겹침: "+strings.Join(clash, ", "), "체인에서 dkctl kubeconfig가 먼저 읽히므로 사용자 컨텍스트가 가려집니다. 사용자 쪽 이름을 바꾸세요")
			} else {
				add(levelOK, "컨텍스트 이름", "충돌 없음", "")
			}
		}
	}

	// 9. Windows console host.
	if e.goos == "windows" {
		switch {
		case e.getenv("WT_SESSION") != "":
			add(levelOK, "터미널", "Windows Terminal", "")
		case e.getenv("MSYSTEM") != "" || strings.Contains(e.getenv("TERM_PROGRAM"), "mintty"):
			add(levelWarn, "터미널", "mintty/Git Bash에서는 dkctl tui 표시가 깨질 수 있습니다", "Windows Terminal을 권장합니다")
		case e.getenv("ConEmuPID") != "":
			add(levelWarn, "터미널", "ConEmu는 권장하지 않습니다", "Windows Terminal을 권장합니다")
		default:
			add(levelInfo, "터미널", "콘솔 호스트를 확인할 수 없습니다(conhost일 수 있음)", "Windows Terminal을 권장합니다")
		}
	}

	// 10. K9S_CONFIG_DIR in the user's environment.
	if v := e.getenv("K9S_CONFIG_DIR"); v != "" {
		add(levelInfo, "K9S_CONFIG_DIR", fmt.Sprintf("설정되어 있지만(%s) dkctl tui는 %s를 씁니다", v, p.K9sDir()), "다른 디렉터리는 'dkctl tui --dkctl-k9s-dir <dir>'로 지정하세요")
	}

	// 11. Windows HOME vs USERPROFILE.
	if e.goos == "windows" {
		h, up := e.getenv("HOME"), e.getenv("USERPROFILE")
		if h != "" && up != "" && !strings.EqualFold(filepath.Clean(h), filepath.Clean(up)) {
			af := awsprof.DefaultFiles()
			add(levelWarn, "홈 디렉터리", fmt.Sprintf("HOME(%s)과 USERPROFILE(%s)이 다릅니다. dkctl 홈 %s, kubeconfig 기본 %s, AWS config %s, AWS credentials %s",
				h, up, p.Root, filepath.Join(home.UserHome(), ".kube", "config"), af.Config, af.Credentials),
				"도구마다 다른 홈의 파일을 읽을 수 있습니다. HOME을 지우거나 USERPROFILE과 맞추세요")
		}
	}

	// 12. rw current-context.
	if a, err := kubeconfig.ActiveContext(chainFiles(p, nil), ""); err == nil && a.RW {
		add(levelWarn, "current-context", "[주의] 쓰기 권한 컨텍스트 유지 중: "+a.Context, "읽기전용으로 돌아가려면 'dkctl use <cluster>'")
	}

	// 14. DKCTL_EXTRA_ENDPOINT_HOSTS.
	if v := e.getenv(catalog.EnvExtraEndpointHosts); v != "" {
		add(levelWarn, catalog.EnvExtraEndpointHosts, "설정됨: "+v+" (EKS 외 엔드포인트 허용)", "테스트가 아니면 이 변수를 지우세요")
	}

	// 15. ownership/permissions of the home and cache dirs (Unix).
	if e.goos != "windows" {
		var bad []string
		for _, d := range []string{p.Root, p.CacheDir()} {
			if _, err := os.Stat(d); err != nil {
				continue
			}
			if err := eksauth.DirSecure(d); err != nil {
				bad = append(bad, err.Error())
			}
		}
		if len(bad) > 0 {
			add(levelFail, "권한", strings.Join(bad, "; "), "chmod 700으로 바꾸거나 본인 소유 경로를 --home으로 지정하세요. 그동안 토큰 캐시는 쓰지 않습니다")
		} else {
			add(levelOK, "권한", "dkctl 홈과 캐시 디렉터리 안전", "")
		}
	}
	return out
}

func missingMsg(missing []string) []string {
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	return []string{"없음: " + strings.Join(missing, ", ")}
}

// needsSSO reports whether any required profile resolves to an SSO root.
func needsSSO(cc *catalog.ClusterCatalog, uc *userconfig.UserConfig, set *awsprof.Set) bool {
	for _, c := range cc.Clusters {
		rp, err := resolvedProfiles(uc, c)
		if err != nil {
			continue
		}
		for _, prof := range []string{rp.RO, rp.RW} {
			if prof == "" || !set.Exists(prof) {
				continue
			}
			if r, err := set.Resolve(prof); err == nil && r.Kind == awsprof.KindSSO {
				return true
			}
		}
	}
	return false
}

// checkWritable creates and removes a temp file in dir (creating dir).
func checkWritable(dir string) error {
	if err := os.MkdirAll(dir, home.DirPerm); err != nil {
		return fmt.Errorf("%s를 만들 수 없습니다: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".doctor-*")
	if err != nil {
		return fmt.Errorf("%s에 쓸 수 없습니다: %w", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}
