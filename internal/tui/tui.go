// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package tui prepares the environment for the embedded k9s fork and runs it
// as `dkctl tui`.
package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	k9scmd "github.com/derailed/k9s/cmd"
	"golang.org/x/term"

	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/k9scfg"
	"github.com/ideyedi/dkctl/internal/kubectlx"
	"github.com/ideyedi/dkctl/internal/logx"
	"github.com/ideyedi/dkctl/internal/shim"
)

// EnvNonInteractive disables interactive prompts of `dkctl eks token`.
const EnvNonInteractive = "DKCTL_NONINTERACTIVE"

// EnvExecLog is the file `dkctl eks token` appends its errors to instead of
// writing them to stderr, which k9s owns while the TUI runs.
const EnvExecLog = "DKCTL_EXEC_LOG"

// ExecLogFile is the EnvExecLog file name inside the k9s logs directory.
const ExecLogFile = "exec-credential.log"

// k9sLogFile is the default k9s log file name inside K9S_LOGS_DIR.
const k9sLogFile = "k9s.log"

// k9sRuntimeDirs are created by k9s inside K9S_CONFIG_DIR. dkctl creates
// them first so that they are private (0700).
var k9sRuntimeDirs = []string{"benchmarks", "clusters", "screen-dumps", "skins"}

// PrerequisitesURL is the cluster-side setup guide (access entries).
// Users install a binary, so it is a full URL, not a repository path.
const PrerequisitesURL = "https://github.com/ideyedi/dkctl/blob/main/docs/eks-prerequisites.md"

// Replaceable in tests.
var (
	executeK9s   = k9scmd.ExecuteArgs
	setupLogging = k9scmd.SetupLogging
	// installGuard and setPrivateUmask wrap the k9s run (terminal restore
	// on signals, private file modes).
	installGuard    = guardTerminal
	setPrivateUmask = privateUmask
)

// stderrIsTerminal is replaceable in tests.
var stderrIsTerminal = func() bool { return term.IsTerminal(int(os.Stderr.Fd())) }

// FlagK9sDir is the dkctl-only flag that selects another k9s config dir.
const FlagK9sDir = "--dkctl-k9s-dir"

// Use is the command name shown in k9s help.
const Use = "dkctl tui"

// Hooks are wired by the CLI layer (standard config, EKS pre-auth, rw
// indicator) to keep this package free of import cycles. Nil hooks are
// skipped.
type Hooks struct {
	// AutoApply runs `dkctl config apply` (under the standard lock) when the
	// standard config is synced but the k9s directory is missing. It reports
	// whether the standard config exists at all.
	AutoApply func(p home.Paths, k9sDir string) (synced bool, err error)
	// PreAuth obtains an EKS token for the effective context before k9s
	// starts (interactive MFA/SSO prompts happen here).
	PreAuth func(p home.Paths, k9sArgs []string, context string) error
	// EffectiveContext returns the effective context: the --context argument
	// if given, else the current-context of the KUBECONFIG chain (or of the
	// --kubeconfig file in k9sArgs).
	EffectiveContext func(p home.Paths, k9sArgs []string) (name string, dkctlOwned, rw bool, err error)
	// LookupContext returns the API server URL of a context in the
	// kubeconfig files k9s uses. A context that is not defined there is
	// reported as *ContextNotFoundError, a missing --kubeconfig file as
	// *KubeconfigNotFoundError. It is also called with an empty context
	// (no current-context) so that a missing file is still reported.
	LookupContext func(p home.Paths, k9sArgs []string, context string) (server string, err error)
	// ProbeAuth asks the API server of a dkctl context, with a short
	// timeout, whether it accepts the credentials. It returns the HTTP
	// status (401 or 403) of a rejection and 0 otherwise, including when the
	// server cannot be reached (k9s reports that itself).
	ProbeAuth func(p home.Paths, k9sArgs []string, context string) int
	// Stdout receives the dkctl part of the help output.
	Stdout io.Writer
	// Stderr receives notices.
	Stderr io.Writer
}

// ContextNotFoundError reports a --context that the kubeconfig chain (or
// the --kubeconfig file) does not define.
type ContextNotFoundError struct {
	Name      string
	Available []string
	// Kubeconfig is the --kubeconfig file k9s was given, if any. Then the
	// dkctl chain is not used and 'dkctl config sync' cannot add the
	// context.
	Kubeconfig string
}

func (e *ContextNotFoundError) Error() string {
	avail := strings.Join(e.Available, ", ")
	if e.Kubeconfig != "" {
		if avail == "" {
			avail = "없음"
		}
		return fmt.Sprintf("--kubeconfig 파일에 없는 컨텍스트입니다: %q (파일: %s). 사용 가능: %s", e.Name, e.Kubeconfig, avail)
	}
	if avail == "" {
		// The dkctl contexts come from the standard config: 'dkctl use'
		// only switches between them and fails before the first sync.
		return fmt.Sprintf("kubeconfig에 없는 컨텍스트입니다: %q. 사용할 수 있는 컨텍스트가 아직 없습니다. 'dkctl config sync'를 실행하세요", e.Name)
	}
	return fmt.Sprintf("kubeconfig에 없는 컨텍스트입니다: %q. 사용 가능: %s", e.Name, avail)
}

// KubeconfigNotFoundError reports a --kubeconfig file that does not exist.
// k9s cannot start without it, so Run stops before k9s.
type KubeconfigNotFoundError struct {
	Path string
}

func (e *KubeconfigNotFoundError) Error() string {
	return fmt.Sprintf("--kubeconfig 파일이 없습니다: %s. 경로를 확인하세요", e.Path)
}

// HelpText is the dkctl part of `dkctl tui --help`, printed before the k9s
// help.
const HelpText = `dkctl 전용 플래그(k9s로 넘기지 않습니다):
  --dkctl-k9s-dir <dir>   다른 k9s 설정 디렉터리를 씁니다(K9S_CONFIG_DIR). dkctl이 이 디렉터리를 관리합니다
자세한 설명: dkctl help tui
아래는 k9s 도움말입니다. 'dkctl [command]'는 'dkctl tui [command]'로 읽으세요.

`

// isHelp reports whether args ask for help (-h, --help or the help
// subcommand).
func isHelp(args []string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return firstNonFlag(args) == "help"
}

// SplitDkctlFlags removes --dkctl-k9s-dir (both forms) from args (stopping
// at "--") and returns its value and the remaining args. The result is
// never nil.
func SplitDkctlFlags(args []string) (k9sDir string, rest []string, err error) {
	rest = []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if a == FlagK9sDir {
			if i+1 >= len(args) || args[i+1] == "" {
				return "", nil, fmt.Errorf("%s 값이 없습니다", FlagK9sDir)
			}
			k9sDir = args[i+1]
			i++
			continue
		}
		if v, ok := strings.CutPrefix(a, FlagK9sDir+"="); ok {
			if v == "" {
				return "", nil, fmt.Errorf("%s 값이 없습니다", FlagK9sDir)
			}
			k9sDir = v
			continue
		}
		rest = append(rest, a)
	}
	return k9sDir, rest, nil
}

// k9sSubcommands run without a cluster connection.
var k9sSubcommands = map[string]bool{"info": true, "version": true, "help": true, "completion": true}

// NeedsCluster reports whether k9s args start the TUI (and therefore need a
// pre-issued token). info/version/help/completion and -h/--help do not.
func NeedsCluster(args []string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "-h" || a == "--help" {
			return false
		}
	}
	if first := firstNonFlag(args); first != "" && k9sSubcommands[first] {
		return false
	}
	return true
}

// k9s flags that take a value (needed to find the first positional arg).
var k9sValueFlags = map[string]bool{
	"-r": true, "--refresh": true, "-l": true, "--logLevel": true, "--logFile": true,
	"-c": true, "--command": true, "--screen-dump-dir": true,
	"--kubeconfig": true, "--request-timeout": true, "--context": true, "--cluster": true,
	"--user": true, "-n": true, "--namespace": true, "--as": true, "--as-group": true,
	"--certificate-authority": true, "--client-key": true, "--client-certificate": true, "--token": true,
}

// IsK9sValueFlag reports whether the k9s flag name (without "=value")
// takes its value in the next argument.
func IsK9sValueFlag(name string) bool { return k9sValueFlags[name] }

// secretValueFlags carry a credential as their value. Their values never
// reach the dkctl log (spec 12.4).
var secretValueFlags = map[string]bool{"--token": true, "--password": true}

// redactArgs returns a copy of args with the values of secretValueFlags
// ("--token X" and "--token=X") replaced by "***".
func redactArgs(args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i := 0; i < len(out); i++ {
		a := out[i]
		if secretValueFlags[a] {
			if i+1 < len(out) {
				out[i+1] = "***"
				i++
			}
			continue
		}
		if name, _, ok := strings.Cut(a, "="); ok && secretValueFlags[name] {
			out[i] = name + "=***"
		}
	}
	return out
}

func firstNonFlag(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") && k9sValueFlags[a] {
				i++
			}
			continue
		}
		return a
	}
	return ""
}

// ContextArg returns the --context value in k9s args, if any.
func ContextArg(args []string) string {
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == "--context" && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, "--context="); ok {
			return v
		}
	}
	return ""
}

// Run starts k9s with args (after dkctl global flags were stripped) and
// returns the process exit code.
func Run(p home.Paths, rawArgs []string, h Hooks) int {
	stderr := h.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	stdout := h.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "오류: "+format+"\n", a...)
		return 1
	}

	// The user's own K9S_CONFIG_DIR, read before prepareEnv replaces it.
	userK9sDir := userK9sConfigDir(p)

	// 1) dkctl-only flags.
	k9sDir, args, err := SplitDkctlFlags(rawArgs)
	if err != nil {
		return fail("%v", err)
	}
	if k9sDir == "" {
		k9sDir = p.K9sDir()
	} else {
		if k9sDir, err = resolveK9sDir(p, FlagK9sDir, k9sDir, userK9sDir); err != nil {
			return fail("%v", err)
		}
		if w := UnmanagedK9sDirWarning(k9sDir); w != "" {
			fmt.Fprintln(stderr, w)
		}
	}

	// info, version, help and completion go to k9s as they are (spec 5.1,
	// 6.3); only the cluster steps (terminal, token, probe) are skipped.
	needs := NeedsCluster(args)
	if isHelp(args) {
		fmt.Fprint(stdout, HelpText)
	}

	// The TUI needs a terminal; fail before k9s prints its usage text.
	var tty *os.File
	if needs {
		if tty, err = openTTY(); err != nil {
			logx.Debug("no terminal", "error", err)
			return fail("dkctl tui는 터미널(TTY)에서 실행해야 합니다")
		}
		defer func() { _ = tty.Close() }()
		if err := checkTERM(); err != nil {
			return fail("%v", err)
		}
	}

	// 2) Standard config: apply when synced but the k9s dir is missing
	// (every invocation, info/version/help included: otherwise the forced
	// config.yaml below would create the directory and a later TUI start
	// would never apply the standard). The hook also prints the start-up
	// notices of interactive commands (recovery, stale sync, kubeconfig
	// command path).
	synced := false
	if h.AutoApply != nil {
		if synced, err = h.AutoApply(p, k9sDir); err != nil {
			return fail("k9s 설정을 적용하지 못했습니다: %v", err)
		}
	}
	// Spec 6.2.5: the TUI starts with an empty k9s config and tells the
	// user to sync. info/version/help do not start it.
	if !synced && needs {
		fmt.Fprintln(stderr, "표준 설정이 아직 동기화되지 않았습니다. 'dkctl config sync'를 실행하세요.")
	}
	// The forced keys (no release check, no image scans) hold in every case.
	if err := k9scfg.EnsureForcedConfig(k9sDir); err != nil {
		return fail("%v", err)
	}

	// 3) Environment.
	if err := prepareEnv(p, k9sDir, args, stderr); err != nil {
		return fail("%v", err)
	}

	// 4) Pre-issue the EKS token for the effective context (interactive).
	// 6) rw indicator.
	ctxName, owned := "", false
	if needs && h.EffectiveContext != nil {
		name, isOwned, rw, err := h.EffectiveContext(p, args)
		if err != nil {
			logx.Debug("effective context", "error", err)
		} else {
			ctxName, owned = name, isOwned
			if code, stop := preflight(p, args, h, stderr, name, isOwned, rw); stop {
				return code
			}
		}
	}

	// 5) No interactive prompts from exec plugins inside the TUI, and their
	// errors go to a log file instead of over the k9s screen.
	_ = os.Setenv(EnvNonInteractive, "1")
	execLog := filepath.Join(p.LogsK9sDir(), ExecLogFile)
	_ = os.Setenv(EnvExecLog, execLog)

	// 7) kubectl calls from k9s go to `dkctl kubectl`.
	self, err := shim.ExecutableFunc()
	if err != nil {
		return fail("dkctl 실행 파일 경로를 알 수 없습니다: %v", err)
	}
	k9scmd.SetKubectl(self, "kubectl")

	// 8) klog -> k9s log file.
	if err := setupLogging(args); err != nil {
		return fail("%v", err)
	}

	// 9) Run. client-go chmods its disk cache files to 0660 itself (the
	// umask does not apply), so dkctl tightens them (spec 5.5.1): before
	// k9s starts, on every run (k9s quits with os.Exit, so files of the
	// previous run are fixed here), about 2.5s after k9s starts and then
	// periodically while the TUI runs, after k9s returns and when a signal
	// ends the run.
	tighten := func() { tightenKubeCache(p) }
	tighten()
	stopTicker := func() {}
	if needs {
		stopTicker = tightenPeriodically(tighten, kubeCacheTightenFirst, kubeCacheTightenInterval)
	}
	logx.Debug("starting k9s", "context", ctxName, "args", redactArgs(args),
		"K9S_CONFIG_DIR", k9sDir, "K9S_LOGS_DIR", p.LogsK9sDir(), "KUBECONFIG", os.Getenv("KUBECONFIG"),
		"KUBECACHEDIR", os.Getenv("KUBECACHEDIR"), EnvExecLog, execLog)
	restoreUmask := setPrivateUmask()
	release := installGuard(tty, tighten)
	err = executeK9s(Use, args)
	stopTicker()
	release()
	restoreUmask()
	tighten()
	if err != nil {
		logx.Debug("k9s exited with an error", "error", err)
		if !needs {
			return 1
		}
		// The cause comes first: an error before k9s set up its log (for
		// example an unusable terminal) is not in k9s.log.
		msg := fmt.Sprintf("k9s가 오류로 종료되었습니다(%s). 자세한 내용: %s", oneLine(err.Error()), k9sLogPath(p, args))
		if owned {
			msg += fmt.Sprintf(", %s (인증 문제인지 확인하는 명령: dkctl auth whoami --context %s)", execLog, ctxName)
		}
		return fail("%s", msg)
	}
	return 0
}

// preflight runs the checks that need the effective context before k9s
// starts: the --context exists, the EKS token is issued (interactive) and
// accepted by the API server. It also prints the rw indicator and a
// "connecting" line. stop is true when Run must return code.
func preflight(p home.Paths, args []string, h Hooks, stderr io.Writer, name string, owned, rw bool) (code int, stop bool) {
	server := ""
	if h.LookupContext != nil {
		s, err := h.LookupContext(p, args, name)
		var nf *ContextNotFoundError
		var kf *KubeconfigNotFoundError
		switch {
		case errors.As(err, &kf):
			fmt.Fprintf(stderr, "오류: %v\n", err)
			return 1, true
		case errors.As(err, &nf) && ContextArg(args) != "":
			fmt.Fprintf(stderr, "오류: %v\n", err)
			return 1, true
		case err != nil:
			logx.Debug("lookup context", "context", name, "error", err)
		default:
			server = s
		}
	}
	if owned && h.PreAuth != nil {
		if err := h.PreAuth(p, args, name); err != nil {
			fmt.Fprintf(stderr, "오류: 컨텍스트 %q 인증에 실패했습니다: %v\n", name, err)
			fmt.Fprintln(stderr, "다른 컨텍스트를 보려면 'dkctl tui --context <context>'로 지정하세요.")
			return 1, true
		}
	}
	tty := stderrIsTerminal()
	if owned && rw && tty {
		fmt.Fprintf(stderr, "[rw] %s\n", name)
	}
	if tty && name != "" {
		if server != "" {
			fmt.Fprintf(stderr, "클러스터에 연결 중: %s (%s)…\n", name, server)
		} else {
			fmt.Fprintf(stderr, "클러스터에 연결 중: %s…\n", name)
		}
	}
	if owned && h.ProbeAuth != nil {
		// The probe runs the exec plugin: no prompts (the token is cached).
		_ = os.Setenv(EnvNonInteractive, "1")
		if status := h.ProbeAuth(p, args, name); status != 0 {
			fmt.Fprintf(stderr, "오류: 클러스터가 인증을 거부했습니다(%d). access entry("+PrerequisitesURL+")와 다음 명령의 결과를 확인하세요: dkctl auth whoami --context %s\n", status, name)
			fmt.Fprintln(stderr, "다른 컨텍스트를 보려면 'dkctl tui --context <context>'로 지정하세요.")
			return 1, true
		}
	}
	return 0, false
}

// kubeCacheTightenFirst is when the kube cache is first tightened after
// k9s starts: client-go writes its discovery cache right after connecting,
// and a short session quits with os.Exit before a later tick. After that
// the cache is tightened every kubeCacheTightenInterval. Replaceable in
// tests.
var (
	kubeCacheTightenFirst    = 2500 * time.Millisecond
	kubeCacheTightenInterval = 15 * time.Second
)

// tightenKubeCache restricts the client-go cache under the dkctl home to
// the owner (fsutil.TightenTree). Errors are not reported: they must not
// reach the terminal while k9s owns it, and a file that cannot be changed
// is left as it is.
func tightenKubeCache(p home.Paths) {
	_ = fsutil.TightenTree(p.KubeCacheDir())
}

// tightenPeriodically runs f once after first and then every interval
// until the returned stop func is called. stop waits for a running f to
// finish.
func tightenPeriodically(f func(), first, interval time.Duration) (stop func()) {
	if interval <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTimer(first)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				f()
				t.Reset(interval)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			<-finished
		})
	}
}

// k9sLogPath returns the k9s log file: the --logFile value in args, or
// k9s.log in the dkctl k9s logs directory.
func k9sLogPath(p home.Paths, args []string) string {
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == "--logFile" && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, "--logFile="); ok {
			return v
		}
	}
	return filepath.Join(p.LogsK9sDir(), k9sLogFile)
}

// oneLine collapses the whitespace (including line breaks) in s.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func prepareEnv(p home.Paths, k9sDir string, args []string, stderr io.Writer) error {
	for _, d := range append([]string{k9sDir}, k9sRuntimeDirs...) {
		if d != k9sDir {
			d = filepath.Join(k9sDir, d)
		}
		if err := fsutil.EnsureDir(d); err != nil {
			return err
		}
	}
	if err := fsutil.EnsureDir(p.LogsK9sDir()); err != nil {
		return err
	}
	// Always ours, even if the user set K9S_CONFIG_DIR.
	if err := os.Setenv("K9S_CONFIG_DIR", k9sDir); err != nil {
		return err
	}
	if err := os.Setenv("K9S_LOGS_DIR", p.LogsK9sDir()); err != nil {
		return err
	}
	// k9s uses client-go's disk cache (KUBECACHEDIR or ~/.kube/cache).
	// client-go would create it 0750; dkctl creates it 0700 first.
	if os.Getenv("KUBECACHEDIR") == "" {
		if err := fsutil.EnsureDir(p.CacheDir()); err != nil {
			return err
		}
		if err := fsutil.EnsureDir(p.KubeCacheDir()); err != nil {
			return err
		}
		if err := os.Setenv("KUBECACHEDIR", p.KubeCacheDir()); err != nil {
			return err
		}
	}
	if err := kubectlx.ApplyKubeconfigChain(p, args); err != nil {
		return err
	}
	// Spec 5.4 and 6.3 step 3: the shim is (re)made on every start.
	if _, err := shim.Ensure(p); err != nil {
		fmt.Fprintf(stderr, "경고: kubectl shim을 만들지 못했습니다: %v\n", err)
	}
	if _, err := os.Stat(p.BinDir()); err == nil {
		kubectlx.SetProcessPathPrepend(p.BinDir())
	}
	return nil
}
