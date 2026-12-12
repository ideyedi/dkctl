// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package tui prepares the environment for the embedded k9s fork and runs it
// as `dkctl tui`.
package tui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	k9scmd "github.com/derailed/k9s/cmd"
	"golang.org/x/term"

	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/k9scfg"
	"github.com/ideyedi/dkctl/internal/kubectlx"
	"github.com/ideyedi/dkctl/internal/shim"
)

// EnvNonInteractive disables interactive prompts of `dkctl eks token`.
const EnvNonInteractive = "DKCTL_NONINTERACTIVE"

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
	// Stderr receives notices.
	Stderr io.Writer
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
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "오류: "+format+"\n", a...)
		return 1
	}

	// 1) dkctl-only flags.
	k9sDir, args, err := SplitDkctlFlags(rawArgs)
	if err != nil {
		return fail("%v", err)
	}
	if k9sDir == "" {
		k9sDir = p.K9sDir()
	} else if k9sDir, err = filepath.Abs(k9sDir); err != nil {
		return fail("%v", err)
	}

	// 2) Standard config: apply when synced but the k9s dir is missing.
	synced := false
	if h.AutoApply != nil {
		if synced, err = h.AutoApply(p, k9sDir); err != nil {
			return fail("k9s 설정을 적용하지 못했습니다: %v", err)
		}
	}
	if !synced {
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
	if NeedsCluster(args) && h.EffectiveContext != nil {
		name, owned, rw, err := h.EffectiveContext(p, args)
		if err == nil && owned {
			if h.PreAuth != nil {
				if err := h.PreAuth(p, args, name); err != nil {
					fmt.Fprintf(stderr, "오류: 컨텍스트 %q 인증에 실패했습니다: %v\n", name, err)
					fmt.Fprintln(stderr, "다른 컨텍스트를 보려면 'dkctl tui --context <context>'로 지정하세요.")
					return 1
				}
			}
			if rw && stderrIsTerminal() {
				fmt.Fprintf(stderr, "[rw] %s\n", name)
			}
		}
	}

	// 5) No interactive prompts from exec plugins inside the TUI.
	_ = os.Setenv(EnvNonInteractive, "1")

	// 7) kubectl calls from k9s go to `dkctl kubectl`.
	self, err := shim.ExecutableFunc()
	if err != nil {
		return fail("dkctl 실행 파일 경로를 알 수 없습니다: %v", err)
	}
	k9scmd.SetKubectl(self, "kubectl")

	// 8) klog -> k9s log file.
	if err := k9scmd.SetupLogging(args); err != nil {
		return fail("%v", err)
	}

	// 9) Run.
	if err := k9scmd.ExecuteArgs(Use, args); err != nil {
		return 1
	}
	return 0
}

func prepareEnv(p home.Paths, k9sDir string, args []string, stderr io.Writer) error {
	if err := fsutil.EnsureDir(k9sDir); err != nil {
		return err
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
	if os.Getenv("KUBECACHEDIR") == "" {
		if err := os.Setenv("KUBECACHEDIR", p.KubeCacheDir()); err != nil {
			return err
		}
	}
	if err := kubectlx.ApplyKubeconfigChain(p, args); err != nil {
		return err
	}
	if _, err := shim.Ensure(p); err != nil {
		fmt.Fprintf(stderr, "경고: kubectl shim을 만들지 못했습니다: %v\n", err)
	}
	if _, err := os.Stat(p.BinDir()); err == nil {
		kubectlx.SetProcessPathPrepend(p.BinDir())
	}
	return nil
}
