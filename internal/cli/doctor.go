// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/kubectl/pkg/config"
	"k8s.io/kubectl/pkg/kuberc"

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
	// homeErr is set when the dkctl home cannot be used (it does not
	// resolve, or it cannot be created or written): check 1 reports it
	// and the checks that need the home are skipped. homePath is the home
	// path it is about, when known.
	homeErr  error
	homePath string
	// stderr receives the lines the spec wants on stderr besides the
	// report (6.1.7 rw notice); nil drops them.
	stderr io.Writer
}

func newDoctorCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "dkctl 실행 환경을 진단합니다(FAIL이 있으면 종료 코드 1)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// An unusable home (whatever the reason) is check 1; the
			// recovery and the home-reading checks are skipped then.
			p, homeErr := app.Paths()
			homePath := p.Root
			switch {
			case homeErr != nil:
				homePath = homeCandidate(app.homeFlag, os.Getenv)
			default:
				if homeErr = checkWritable(p.Root); homeErr == nil {
					// Recovery notices (6.2.6) and the command-path warning
					// of interactive commands (6.1.3) go to stderr; check 5
					// reports the mismatch in the report as well.
					interactivePreamble(p, app.ErrOut, false)
				}
			}
			env := doctorEnv{p: p, goos: runtime.GOOS, getenv: os.Getenv, lookPath: exec.LookPath, exe: kubeconfig.ExecutableFunc, now: time.Now(), homeErr: homeErr, homePath: homePath, stderr: app.ErrOut}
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
	// skip marks a check that needs the home as not run.
	skip := func(name string) { add(levelInfo, name, msgHomeSkipped, "") }

	// 1. dkctl home writable. An unusable home is reported here, once, and
	// the checks that read it are skipped (no raw errors from each).
	if e.homeErr == nil {
		if err := checkWritable(p.Root); err != nil {
			e.homeErr, e.homePath = err, p.Root
		}
	}
	noHome := e.homeErr != nil
	if noHome {
		msg, fix := diagnoseHome(e.homePath, e.homeErr)
		add(levelFail, "dkctl 홈", msg, fix)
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
	var (
		ld           *standard.Loaded
		uc           *userconfig.UserConfig
		ldErr, ucErr = errDoctorNoHome, errDoctorNoHome
	)
	if noHome {
		skip("사용자 설정")
	} else {
		ld, ldErr = standard.LoadCurrent(p)
		uc, ucErr = userconfig.LoadFrom(p)
		if ucErr != nil {
			add(levelFail, "사용자 설정", ucErr.Error(), "다음 파일을 고치세요: "+p.UserConfig())
		}
	}

	// 3. aws CLI when an SSO profile is used.
	set, setErr := awsprof.LoadDefault()
	if ldErr == nil && ucErr == nil && setErr == nil {
		if needsSSO(ld.Catalog, uc, set) {
			if _, err := e.lookPath("aws"); err != nil {
				add(levelWarn, "aws CLI", "SSO 프로필을 쓰는데 aws CLI가 없습니다", awsCLIInstallFix)
			} else {
				add(levelOK, "aws CLI", "있음", "")
			}
		}
	}

	// 4. standard sync and age.
	switch {
	case noHome:
		skip("표준 설정")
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

	// 5. kubeconfig exec command path. An unparseable dkctl kubeconfig
	// breaks every dkctl kubectl call and apply cannot repair it in place.
	var recorded string
	var rerr error
	if !noHome {
		recorded, rerr = kubeconfig.ReadExecCommand(p.Kubeconfig())
	}
	var pathErr *fs.PathError
	switch {
	case noHome:
		skip("kubeconfig exec 경로")
	case errors.As(rerr, &pathErr):
		// Read error (permissions, ...): moving the file aside is no fix.
		add(levelFail, "kubeconfig exec 경로", "dkctl kubeconfig를 읽을 수 없습니다: "+rerr.Error(), "파일과 디렉터리의 권한을 확인하세요: "+p.Kubeconfig())
	case rerr != nil:
		add(levelFail, "kubeconfig exec 경로", "dkctl kubeconfig를 해석할 수 없습니다: "+rerr.Error(), kubeconfig.RecoveryHint(p.Kubeconfig()))
	default:
		exe, err := e.exe()
		switch {
		case err != nil:
		case recorded == "":
			add(levelInfo, "kubeconfig exec 경로", "dkctl 컨텍스트 없음", "")
		case filepath.Clean(recorded) != filepath.Clean(exe):
			add(levelWarn, "kubeconfig exec 경로", fmt.Sprintf("kubeconfig의 실행 파일: %s, 현재 실행 파일: %s", recorded, exe), "'dkctl config apply'를 실행하세요")
		default:
			add(levelOK, "kubeconfig exec 경로", exe, "")
		}
	}

	// kuberc credential plugin policy that blocks the recorded exec command.
	if r := checkKuberc(e, recorded); r != nil {
		out = append(out, *r)
	}

	// Leftover client-go kubeconfig lock: use/apply wait for it and fail.
	lockPath := p.Kubeconfig() + ".lock"
	if fi, err := os.Lstat(lockPath); noHome || err != nil {
		// No home to look in, or no lock.
	} else if e.now.Sub(fi.ModTime()) > staleLockAge {
		add(levelWarn, "kubeconfig 잠금", fmt.Sprintf("남은 잠금 파일: %s (%s 전 생성)", lockPath, e.now.Sub(fi.ModTime()).Round(time.Second)), "실행 중인 kubectl/dkctl이 없으면 삭제하세요: rm "+lockPath)
	}

	// 6. shim.
	if noHome {
		skip("kubectl shim")
	} else if fresh, err := shim.IsFresh(p); err != nil || !fresh {
		msg := "오래됨"
		if _, lerr := os.Lstat(p.ShimPath()); lerr != nil {
			msg = "없음"
		}
		add(levelWarn, "kubectl shim", fmt.Sprintf("%s (%s)", msg, p.ShimPath()), "'dkctl shim install'을 실행하세요")
	} else {
		add(levelOK, "kubectl shim", p.ShimPath(), "")
	}

	// 7. AWS profiles required by the catalog; 13. ro == rw after overrides.
	if noHome {
		skip("AWS 프로필")
	}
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
					broken = append(broken, profileProblem(r.Profile, r.Problem))
				}
			}
			cfgFile := awsprof.DefaultFiles().Config
			if len(missing) > 0 {
				add(levelFail, "AWS 프로필", strings.Join(missingMsg(missing), "; "), "'dkctl auth profiles --example'로 예시를 확인하고 다음 파일에 추가하세요: "+cfgFile)
			}
			if len(broken) > 0 {
				add(levelFail, "AWS 프로필", strings.Join(broken, "; "), "AWS 설정 파일에서 이 프로필의 설정(source_profile 등)을 고치세요: "+cfgFile)
			}
			if len(missing)+len(broken) == 0 {
				add(levelOK, "AWS 프로필", fmt.Sprintf("%d개 모두 있음", len(rows)), "")
			}
		}
		for _, c := range ld.Catalog.Clusters {
			if rp, err := resolvedProfiles(uc, c); err == nil {
				if msg, same := userconfig.SameProfileWarning(c.Name, rp); same {
					add(levelWarn, "ro/rw 프로필", sameProfileMsg(msg), p.UserConfig()+"의 profiles를 확인하세요")
				}
			}
		}
		out = append(out, ignoredOverrides(ld.Catalog, uc, p.UserConfig())...)
	}

	// 8. context name collisions with the user's kubeconfig. An unreadable
	// user file breaks every dkctl kubectl/tui call (the chain fails to load).
	userNames, unErr := kubeconfig.ContextNames(standard.UserKubeconfigFiles(p))
	if unErr != nil {
		add(levelFail, "사용자 kubeconfig", "KUBECONFIG 체인의 사용자 파일을 읽을 수 없습니다: "+unErr.Error(),
			"이 상태에서는 dkctl kubectl/tui가 모두 실패합니다. 파일을 고치거나 DKCTL_KUBECONFIG_MODE=passthrough 또는 --kubeconfig로 다른 파일을 지정하세요")
	}
	if noHome {
		skip("컨텍스트 이름")
	}
	if ldErr == nil {
		if unErr == nil {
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
	if v := e.getenv("K9S_CONFIG_DIR"); v != "" && !noHome {
		add(levelInfo, "K9S_CONFIG_DIR", fmt.Sprintf("설정되어 있지만(%s) dkctl tui는 다음 디렉터리를 씁니다: %s", v, p.K9sDir()), "다른 디렉터리는 'dkctl tui --dkctl-k9s-dir <dir>'로 지정하세요")
	}

	// 11. Windows HOME vs USERPROFILE.
	if e.goos == "windows" {
		h, up := e.getenv("HOME"), e.getenv("USERPROFILE")
		if h != "" && up != "" && !strings.EqualFold(filepath.Clean(h), filepath.Clean(up)) {
			af := awsprof.DefaultFiles()
			root := p.Root
			if root == "" {
				root = "(사용 불가)"
			}
			add(levelWarn, "홈 디렉터리", fmt.Sprintf("HOME(%s)과 USERPROFILE(%s)이 다릅니다. dkctl 홈 %s, kubeconfig 기본 %s, AWS config %s, AWS credentials %s",
				h, up, root, filepath.Join(home.UserHome(), ".kube", "config"), af.Config, af.Credentials),
				"도구마다 다른 홈의 파일을 읽을 수 있습니다. HOME을 지우거나 USERPROFILE과 맞추세요")
		}
	}

	// 12. rw current-context.
	if noHome {
		// The chain starts with the dkctl kubeconfig.
		skip("current-context")
	} else if a, err := kubeconfig.ActiveContext(chainFiles(p, nil), ""); err == nil && a.RW {
		// 6.1.7: the notice goes to stderr verbatim, and doctor reports
		// it as WARN.
		if e.stderr != nil {
			fmt.Fprintf(e.stderr, "[주의] 쓰기 권한 컨텍스트 유지 중: %s\n", a.Context)
		}
		add(levelWarn, "current-context", "쓰기 권한 컨텍스트 유지 중: "+a.Context, fmt.Sprintf("읽기전용으로 돌아가려면 'dkctl use %s'", rwCluster(a)))
	}

	// 14. DKCTL_EXTRA_ENDPOINT_HOSTS.
	if v := e.getenv(catalog.EnvExtraEndpointHosts); v != "" {
		add(levelWarn, catalog.EnvExtraEndpointHosts, "설정됨: "+v+" (EKS 외 엔드포인트 허용)", "테스트가 아니면 이 변수를 지우세요")
	}

	// 15. ownership/permissions of the home and cache dirs (Unix).
	// Group/other read access (5.5.1 wants 0700) and writable entries in
	// standard/current are reported as WARN.
	if e.goos != "windows" && noHome {
		skip("권한")
	} else if e.goos != "windows" {
		var bad, loose, looseDirs []string
		for _, d := range []string{p.Root, p.CacheDir()} {
			fi, err := os.Stat(d)
			if err != nil {
				continue
			}
			if err := eksauth.DirSecure(d); err != nil {
				bad = append(bad, err.Error())
			} else if perm := fi.Mode().Perm(); perm&0o077 != 0 {
				loose = append(loose, fmt.Sprintf("%s(%#o)", d, perm))
				looseDirs = append(looseDirs, d)
			}
		}
		var fixes []string
		if len(looseDirs) > 0 {
			fixes = append(fixes, "chmod 700 "+strings.Join(looseDirs, " "))
		}
		if w := groupWritable(p.StandardCurrent(), 3); len(w) > 0 {
			loose = append(loose, "group/other 쓰기 가능: "+strings.Join(w, ", "))
			fixes = append(fixes, "chmod -R go-rwx "+p.StandardCurrent())
		}
		switch {
		case len(bad) > 0:
			add(levelFail, "권한", strings.Join(bad, "; "), "chmod 700으로 바꾸거나 본인 소유 경로를 --home으로 지정하세요. 그동안 토큰 캐시는 쓰지 않습니다")
		case len(loose) == 0:
			add(levelOK, "권한", "dkctl 홈과 캐시 디렉터리 안전", "")
		}
		if len(loose) > 0 {
			add(levelWarn, "권한", "다른 사용자가 접근할 수 있습니다: "+strings.Join(loose, "; "), strings.Join(fixes, "; "))
		}
	}
	return out
}

// ignoredOverrides reports config.yaml profile overrides that dkctl
// silently ignores: keys that name no catalog cluster and rw profiles for
// clusters without rw access.
func ignoredOverrides(cc *catalog.ClusterCatalog, uc *userconfig.UserConfig, path string) []checkResult {
	var unknown, noRW []string
	for name, o := range uc.Profiles {
		c := cc.Find(name)
		switch {
		case c == nil:
			unknown = append(unknown, strconv.Quote(name))
		case o.RW != "" && !c.HasRW():
			noRW = append(noRW, strconv.Quote(name))
		}
	}
	sort.Strings(unknown)
	sort.Strings(noRW)
	var out []checkResult
	fix := path + "의 profiles를 확인하세요"
	if len(unknown) > 0 {
		out = append(out, checkResult{levelWarn, "사용자 설정 profiles", fmt.Sprintf("카탈로그에 없는 클러스터: %s (사용 가능: %s)", strings.Join(unknown, ", "), strings.Join(cc.Names(), ", ")), fix})
	}
	if len(noRW) > 0 {
		out = append(out, checkResult{levelWarn, "사용자 설정 profiles", "rw 권한이 없는 클러스터라 rw 프로필을 쓰지 않습니다: " + strings.Join(noRW, ", "), fix})
	}
	return out
}

// errDoctorNoHome stands in for the home-based loads skipped when the dkctl
// home is not usable (check 1 reports why).
var errDoctorNoHome = errors.New("dkctl 홈을 쓸 수 없습니다")

// msgHomeSkipped is the INFO text of a check skipped for an unusable home.
const msgHomeSkipped = "홈을 쓸 수 없어 건너뜀"

// otherHomeHint is the remedy of check 1 that always works.
const otherHomeHint = "다른 경로를 쓰려면 --home 또는 DKCTL_HOME을 지정하세요"

// homeCandidate is the dkctl home path that home.Resolve looks at (flag,
// then DKCTL_HOME, then <user home>/.dkctl, with a leading "~" expanded),
// for check 1 when Resolve failed. It is empty when unknown.
func homeCandidate(flag string, getenv func(string) string) string {
	dir := flag
	if dir == "" {
		dir = getenv(home.EnvHome)
	}
	uh := home.UserHome()
	if dir == "" {
		if uh == "" {
			return ""
		}
		dir = filepath.Join(uh, home.DirName)
	}
	if rest, ok := strings.CutPrefix(dir, "~"); ok && (rest == "" || rest[0] == '/' || (runtime.GOOS == "windows" && rest[0] == '\\')) {
		if uh == "" {
			return ""
		}
		dir = uh + rest
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	return abs
}

// diagnoseHome is the check-1 message and fix for an unusable dkctl home
// at path (empty when unknown); err is why it is unusable. The message
// carries no "dkctl 홈" prefix (the row name has it) and a single remedy.
func diagnoseHome(path string, err error) (msg, fix string) {
	if path != "" {
		li, lerr := os.Lstat(path) //nolint:gosec // G703: the user names the dkctl home
		fi, serr := os.Stat(path)  //nolint:gosec // G703: as above
		switch {
		case lerr == nil && li.Mode()&os.ModeSymlink != 0 && errors.Is(serr, fs.ErrNotExist):
			return "없는 경로를 가리키는 심볼릭 링크입니다: " + path,
				"링크를 지우면 dkctl이 그 자리에 디렉터리를 새로 만듭니다. " + otherHomeHint
		case serr == nil && !fi.IsDir():
			return "디렉터리가 아닌 파일입니다: " + path,
				"파일을 옮기거나 지우면 dkctl이 그 자리에 디렉터리를 새로 만듭니다. " + otherHomeHint
		case errors.Is(serr, syscall.ENOTDIR) || errors.Is(err, syscall.ENOTDIR):
			return "상위 경로 중에 디렉터리가 아닌 파일이 있습니다: " + path, otherHomeHint
		}
	}
	if errors.Is(err, fs.ErrPermission) {
		// A home that does not exist yet cannot be created: blame the
		// nearest existing directory above it, whose mode is the cause.
		if dir, mode, ok := existingAncestor(path); ok {
			return fmt.Sprintf("상위 디렉터리에 권한이 없어 홈을 만들 수 없습니다: %s (모드 %04o, 홈 경로: %s)", dir, mode.Perm(), path),
				fmt.Sprintf("본인 소유인지 확인하고 'chmod u+rwx %s'로 권한을 주세요. %s", dir, otherHomeHint)
		}
		// Name the home, not a temp file inside it (or a path above it).
		where := path
		var pe *fs.PathError
		if errors.As(err, &pe) && (path == "" || !strings.HasPrefix(pe.Path, path)) {
			where = pe.Path
		}
		return "권한이 없어 쓸 수 없습니다: " + where,
			"본인 소유이고 쓰기 가능한지(chmod 700) 확인하세요. " + otherHomeHint
	}
	msg = strings.TrimPrefix(err.Error(), "dkctl 홈 ")
	if path != "" && !strings.Contains(msg, path) {
		msg += " (" + path + ")"
	}
	if strings.Contains(msg, "DKCTL_HOME") {
		// The error names the remedy itself.
		return msg, ""
	}
	return msg, otherHomeHint
}

// existingAncestor returns, when path is set and does not exist, the
// nearest directory above it that exists and its mode (of the link target
// for a symlink).
func existingAncestor(path string) (string, fs.FileMode, bool) {
	if path == "" {
		return "", 0, false
	}
	if _, err := os.Lstat(path); err == nil { //nolint:gosec // G703: the user names the dkctl home
		return "", 0, false
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if fi, err := os.Stat(dir); err == nil { //nolint:gosec // G703: as above
			return dir, fi.Mode(), true
		}
		if filepath.Dir(dir) == dir {
			return "", 0, false
		}
	}
}

// checkKuberc reports a kuberc that breaks the embedded kubectl, and a
// kuberc credential plugin policy that keeps the embedded kubectl and k9s
// from running the dkctl exec plugin recorded in the dkctl kubeconfig
// (recorded, empty when there is none). The kuberc is $KUBERC or
// <user home>/.kube/kuberc, as kubectl reads it; KUBERC=off disables it.
// kubectl fails every command when an explicit $KUBERC cannot be loaded
// (FAIL here); a missing default kuberc is fine and an unparseable one is
// only warned about and ignored by kubectl (WARN here). The policy match
// follows client-go: an entry allows the plugin when it equals the
// recorded path or exec.LookPath of it does. A symlink to the binary
// (e.g. a Homebrew link on PATH) therefore does not match.
func checkKuberc(e doctorEnv, recorded string) *checkResult {
	path := e.getenv("KUBERC")
	explicit := path != ""
	switch path {
	case "off":
		return nil
	case "":
		uh := home.UserHome()
		if uh == "" {
			return nil
		}
		path = filepath.Join(uh, ".kube", "kuberc")
	}
	fi, serr := os.Stat(path) //nolint:gosec // G703: the user's own kuberc
	if !explicit && errors.Is(serr, fs.ErrNotExist) {
		return nil
	}
	// Passing the path makes kuberc treat it as explicit: every load error
	// is returned (a strict-decoding error with a usable result is not).
	pref, err := kuberc.DefaultGetPreferences(path, io.Discard)
	if err != nil {
		cause := strings.TrimPrefix(err.Error(), "kuberc: ")
		// A read error (missing, no permission, a directory) is not a
		// parse error: word the message and remedy for what failed.
		verb, remedy := "해석할", "파일을 고치거나"
		var pe *fs.PathError
		switch {
		case serr == nil && fi.IsDir():
			verb, remedy = "읽을", "디렉터리를 옮기고 그 자리에 kuberc 파일을 두거나"
		case errors.Is(err, fs.ErrNotExist):
			verb, remedy = "읽을", "KUBERC 경로를 고치거나"
		case errors.Is(err, fs.ErrPermission):
			verb, remedy = "읽을", "본인이 읽을 수 있게 권한을 고치거나(chmod 600)"
		case errors.As(err, &pe):
			verb, remedy = "읽을", "파일을 읽을 수 있게 고치거나"
		}
		if explicit {
			return &checkResult{levelFail, "kuberc", fmt.Sprintf("KUBERC에 지정한 파일을 %s 수 없어 dkctl kubectl 명령이 모두 실패합니다. 파일: %s, 오류: %s", verb, path, cause),
				remedy + ", kuberc를 쓰지 않으려면 KUBERC 환경 변수를 지우세요(KUBERC=off로 끌 수도 있습니다)"}
		}
		return &checkResult{levelWarn, "kuberc", fmt.Sprintf("kuberc를 %s 수 없어 kubectl이 명령마다 경고하고 이 파일을 무시합니다. 파일: %s, 오류: %s", verb, path, cause),
			remedy + " 지우세요: " + path}
	}
	if pref == nil || recorded == "" {
		return nil
	}
	name := "kuberc 플러그인 정책"
	fix := fmt.Sprintf("%s의 credentialPluginAllowlist에 다음 항목을 추가하세요: - command: %s (심볼릭 링크가 아닌 실제 경로입니다. dkctl을 옮기거나 업그레이드하면 'dkctl config apply' 후 이 항목도 바꾸세요)", path, recorded)
	switch pref.CredentialPluginPolicy {
	case config.PluginPolicyDenyAll:
		return &checkResult{levelWarn, name, fmt.Sprintf("credentialPluginPolicy: DenyAll이라 dkctl exec 플러그인이 실행되지 않습니다(%s)", path),
			"credentialPluginPolicy를 Allowlist로 바꾸고 " + strings.TrimPrefix(fix, path+"의 ")}
	case config.PluginPolicyAllowlist:
	default:
		return nil
	}
	want := filepath.Clean(recorded)
	if resolved, err := e.lookPath(want); err == nil {
		want = resolved
	}
	var near []string
	for _, entry := range pref.CredentialPluginAllowlist {
		c := entry.Command
		if c == "" {
			continue
		}
		if filepath.Clean(c) == filepath.Clean(recorded) {
			return nil
		}
		resolved, err := e.lookPath(c)
		if err != nil {
			continue
		}
		if resolved == want {
			return nil
		}
		// Same binary through a symlink: client-go compares paths only.
		if realPath(resolved) == realPath(recorded) {
			near = append(near, resolved)
		}
	}
	msg := "credentialPluginAllowlist에 dkctl kubeconfig의 실행 파일이 없어 dkctl 컨텍스트 인증이 실패합니다: " + recorded
	if len(near) > 0 {
		msg += fmt.Sprintf(" (심볼릭 링크 경로는 일치로 보지 않습니다: %s)", strings.Join(near, ", "))
	}
	return &checkResult{levelWarn, name, msg, fix}
}

// realPath is path with symlinks resolved, or path itself on error.
func realPath(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(r)
	}
	return filepath.Clean(path)
}

// staleLockAge is the age after which doctor reports a kubeconfig lock
// file as left over (dkctl and kubectl hold it for milliseconds).
const staleLockAge = 2 * time.Minute

// groupWritable returns up to limit entries under dir (dir included) that
// are group or other writable. Symlinks are judged by their own mode.
func groupWritable(dir string, limit int) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // unreadable entries are not reported here
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		fi, err := d.Info()
		if err == nil && fi.Mode().Perm()&0o022 != 0 {
			out = append(out, path)
			if len(out) >= limit {
				return filepath.SkipAll
			}
		}
		return nil
	})
	return out
}

// awsCLIInstallFix is the check-3 remedy; the row already says the AWS CLI
// is missing, so it does not repeat that (awsInstallHint does).
const awsCLIInstallFix = "SSO 로그인에는 AWS CLI v2가 필요합니다. 설치: https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html"

// profileProblem is the check-7 text of an unusable profile. awsprof
// errors start with "AWS 프로필 '<name>'의 …", which would repeat the row
// name, so that prefix is dropped; a cause naming another profile (the
// missing source_profile) keeps it.
func profileProblem(name, problem string) string {
	for _, q := range []string{"'" + name + "'", strconv.Quote(name)} {
		if rest, ok := strings.CutPrefix(problem, "AWS 프로필 "+q+"의 "); ok {
			return name + "의 " + rest
		}
	}
	return name + ": " + problem
}

// sameProfileMsg is the ro/rw warning text for doctor: without the
// "경고: " prefix (the row is WARN) and without the trailing pointer to
// config.yaml, which the fix line gives with the real path.
func sameProfileMsg(msg string) string {
	msg = strings.TrimPrefix(msg, "경고: ")
	if i := strings.LastIndex(msg, "("); i > 0 && strings.HasSuffix(msg, "의 profiles 확인)") {
		msg = msg[:i]
	}
	return msg
}

// rwCluster is the catalog cluster of the dkctl rw context a: its user is
// "dkctl-<cluster>-rw" (6.1.3); the context name "<cluster>-rw" is the
// fallback.
func rwCluster(a kubeconfig.Active) string {
	suffix := "-" + string(catalog.RW)
	if c, ok := strings.CutPrefix(a.User, kubeconfig.Prefix); ok {
		if c, ok = strings.CutSuffix(c, suffix); ok && c != "" {
			return c
		}
	}
	return strings.TrimSuffix(a.Context, suffix)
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
		return fmt.Errorf("디렉터리를 만들 수 없습니다: %w", err)
	}
	f, err := os.CreateTemp(dir, ".doctor-*")
	if err != nil {
		return fmt.Errorf("%s에 쓸 수 없습니다: %w", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}
