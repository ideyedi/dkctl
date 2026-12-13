// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package kubectlx runs the embedded kubectl (k8s.io/kubectl/pkg/cmd) the
// same way upstream cmd/kubectl does, with dkctl's plugin handler and
// KUBECONFIG chain.
package kubectlx

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/cli-runtime/pkg/genericiooptions"
	kcli "k8s.io/component-base/cli"
	"k8s.io/component-base/logs"
	kcmd "k8s.io/kubectl/pkg/cmd"
	"k8s.io/kubectl/pkg/cmd/plugin"
	"k8s.io/kubectl/pkg/cmd/util"

	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/shim"
)

// Options controls a kubectl run.
type Options struct {
	// ViaArgv0 is true when invoked through the kubectl shim.
	ViaArgv0 bool
}

// Effective is the kubeconfig selection kubectl uses, read from its parsed
// flags after kuberc aliases and defaults were applied. Empty fields mean
// the kubeconfig default (KUBECONFIG chain, current-context, the context's
// user).
type Effective struct {
	Kubeconfig string // --kubeconfig
	Context    string // --context
	User       string // --user
}

// PreRunHook runs right before the kubectl command (or a kubectl plugin)
// runs. Hooks must be cheap and only write to stderr. They do not run for
// shell completion or when the dkctl home cannot be resolved.
type PreRunHook func(p home.Paths, args []string, eff Effective)

// PreRunHooks are executed in order on every kubectl-mode run.
var PreRunHooks []PreRunHook

// FatalHook returns one extra stderr line for the fatal kubectl error
// message msg, or "". It runs only on the failure path.
type FatalHook func(p home.Paths, args []string, eff Effective, msg string) string

// FatalHooks are consulted in order when kubectl exits with an error.
var FatalHooks []FatalHook

// Run executes kubectl with args (without argv[0]) and returns only on
// success; kubectl errors terminate the process via util.CheckErr exactly
// like upstream.
func Run(args []string, opts Options) int {
	p, homeErr := home.Resolve("")
	hasHome := homeErr == nil
	if !hasHome {
		// Chain mode needs the dkctl kubeconfig. With --kubeconfig or
		// passthrough, kubectl needs nothing from the dkctl home (HOME may
		// be unset in CI, cron or systemd): run it like upstream.
		if !HasKubeconfigFlag(args) && !Passthrough() {
			fmt.Fprintf(os.Stderr, "오류: %v\n", homeErr)
			return 1
		}
		// The kubectl cache then stays where upstream kubectl puts it
		// (spec 5.2: dkctl kubectl behaves like upstream). With HOME unset
		// that is the relative .kube/cache, as with upstream; the warning
		// names the directory so it does not appear unannounced.
		fmt.Fprintf(os.Stderr, "경고: dkctl 홈을 쓸 수 없어 dkctl 기능(캐시 위치, rw 표시) 없이 kubectl을 실행합니다(kubectl 캐시: %s): %v\n",
			describeCacheDir(fallbackCacheDir(args)), homeErr)
	}

	if hasHome && opts.ViaArgv0 && shim.CheckStale(p) {
		fmt.Fprintln(os.Stderr, shim.StaleMessage)
	}

	// 1) Upstream argv shape; kubectl internals and cobra read os.Args.
	os.Args = append([]string{"kubectl"}, args...)

	// dkctl writes only under its own home: keep kubectl's discovery and
	// HTTP cache out of ~/.kube/cache unless the user chose a location.
	// Without a usable dkctl home there is nowhere of dkctl's own to put
	// it, so kubectl keeps the upstream default (see the warning above).
	// The home and cache directories are created 0700 first; client-go
	// would create them 0750. client-go also chmods its cache files to 0660
	// explicitly (umask does not apply), so the tree is tightened to
	// 0700/0600 (spec 5.5.1) before kubectl runs, which covers runs that
	// were interrupted (Ctrl-C on -w, logs -f, port-forward), exec'd
	// plugins and older builds, and again when kubectl finishes. A stamp
	// limits both walks to directories that changed since the last one.
	ownCache := hasHome && os.Getenv("KUBECACHEDIR") == ""
	tightenCache := func() {
		if ownCache {
			// Best effort: the cache holds discovery/HTTP data, not tokens.
			_ = fsutil.TightenTreeStamped(p.KubeCacheDir(), p.KubeCacheStamp())
		}
	}
	if ownCache {
		// A failure here only means no disk cache, as with upstream.
		_ = fsutil.EnsureDir(p.KubeCacheDir())
		_ = os.Setenv("KUBECACHEDIR", p.KubeCacheDir())
		tightenCache()
	}
	tightened := false
	tightenAfter := func() {
		if !tightened {
			tightened = true
			tightenCache()
		}
	}

	// 2) KUBECONFIG chain (left alone when --kubeconfig is given).
	if hasHome {
		if err := ApplyKubeconfigChain(p, args); err != nil {
			fmt.Fprintf(os.Stderr, "경고: dkctl kubeconfig를 준비하지 못했습니다: %v\n", err)
		}
	}

	var eff Effective
	runHooks := func() {
		if !hasHome {
			return
		}
		for _, h := range PreRunHooks {
			h(p, args, eff)
		}
	}
	if v, _ := strconv.Atoi(kcmd.GetLogVerbosity(os.Args)); v < 99 {
		// -v=99 and above keep upstream's klog.Fatal path.
		util.BehaviorOnFatal(func(msg string, code int) {
			var hints []string
			if hasHome {
				for _, h := range FatalHooks {
					if s := h(p, args, eff, msg); s != "" {
						hints = append(hints, s)
					}
				}
			}
			printFatal(msg, hints)
			tightenAfter()
			os.Exit(code)
		})
	}

	// 3) Same sequence as upstream cmd/kubectl/kubectl.go.
	_, _ = logs.GlogSetter(kcmd.GetLogVerbosity(os.Args))
	streams := genericiooptions.IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr}
	ph := NewPluginHandler(
		kcmd.NewDefaultPluginHandler(plugin.ValidPluginFilenamePrefixes),
		func() (string, error) {
			if !hasHome {
				return "", homeErr
			}
			return shim.Ensure(p)
		},
	)
	// Plugins run while the command is constructed, before any flag
	// parsing: take the selection from the raw arguments.
	ph.BeforeExecute = func() {
		eff = rawEffective(args)
		runHooks()
	}
	cf := genericclioptions.NewConfigFlags(true).
		WithDeprecatedPasswordFlag().
		WithDiscoveryBurst(300).
		WithDiscoveryQPS(50.0).
		WithWarningPrinter(streams)
	kc := kcmd.NewDefaultKubectlCommandWithArgs(kcmd.KubectlOptions{
		PluginHandler: ph,
		Arguments:     os.Args,
		ConfigFlags:   cf,
		IOStreams:     streams,
	})
	// The hooks run after upstream's PersistentPreRunE: by then kuberc has
	// rewritten the arguments and set its defaults, and the flags are
	// parsed, so cf holds the context and user kubectl will use.
	upstream := kc.PersistentPreRunE
	kc.PersistentPreRunE = func(cmd *cobra.Command, a []string) error {
		if upstream != nil {
			if err := upstream(cmd, a); err != nil {
				return err
			}
		}
		if n := cmd.Name(); n != cobra.ShellCompRequestCmd && n != cobra.ShellCompNoDescRequestCmd {
			eff = configFlagsEffective(cf)
			runHooks()
		}
		return nil
	}
	// kc.SetArgs is deliberately not called: kuberc alias handling rewrites
	// the args at construction time with rootCmd.SetArgs.
	err := kcli.RunNoErrOutput(kc)
	tightenAfter()
	if err != nil {
		util.CheckErr(err)
	}
	return 0
}

// printFatal prints a fatal kubectl message like upstream's default
// handler (with a trailing newline), followed by hint lines.
func printFatal(msg string, hints []string) {
	if msg == "" {
		return
	}
	if !strings.HasSuffix(msg, "\n") {
		msg += "\n"
	}
	fmt.Fprint(os.Stderr, msg)
	for _, h := range hints {
		fmt.Fprintln(os.Stderr, h)
	}
}

func configFlagsEffective(cf *genericclioptions.ConfigFlags) Effective {
	deref := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	return Effective{Kubeconfig: deref(cf.KubeConfig), Context: deref(cf.Context), User: deref(cf.AuthInfoName)}
}

// rawEffective reads --kubeconfig, --context and --user from args ("--name
// v" or "--name=v", before any "--").
func rawEffective(args []string) Effective {
	return Effective{
		Kubeconfig: rawFlagValue(args, "--kubeconfig"),
		Context:    rawFlagValue(args, "--context"),
		User:       rawFlagValue(args, "--user"),
	}
}

func rawFlagValue(args []string, name string) string {
	v := ""
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == name && i+1 < len(args) {
			v = args[i+1]
		} else if s, ok := strings.CutPrefix(a, name+"="); ok {
			v = s
		}
	}
	return v
}

// fallbackCacheDir returns the cache directory upstream kubectl uses for
// args: --cache-dir, else $KUBECACHEDIR, else <user home>/.kube/cache
// (the same rule as cli-runtime's getDefaultCacheDir; home.UserHome is
// client-go's homedir.HomeDir). With no home
// directory at all (HOME unset) that is the relative path .kube/cache.
func fallbackCacheDir(args []string) string {
	if v := rawFlagValue(args, "--cache-dir"); v != "" {
		return v
	}
	if v := os.Getenv("KUBECACHEDIR"); v != "" {
		return v
	}
	return filepath.Join(home.UserHome(), ".kube", "cache")
}

// describeCacheDir names dir for the fallback warning; a relative directory
// is marked as relative to the current directory.
func describeCacheDir(dir string) string {
	if filepath.IsAbs(dir) {
		return dir
	}
	return dir + " (현재 디렉터리 기준)"
}
