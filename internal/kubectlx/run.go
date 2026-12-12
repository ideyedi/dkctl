// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package kubectlx runs the embedded kubectl (k8s.io/kubectl/pkg/cmd) the
// same way upstream cmd/kubectl does, with dkctl's plugin handler and
// KUBECONFIG chain.
package kubectlx

import (
	"fmt"
	"os"

	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/cli-runtime/pkg/genericiooptions"
	kcli "k8s.io/component-base/cli"
	"k8s.io/component-base/logs"
	kcmd "k8s.io/kubectl/pkg/cmd"
	"k8s.io/kubectl/pkg/cmd/plugin"
	"k8s.io/kubectl/pkg/cmd/util"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/shim"
)

// Options controls a kubectl run.
type Options struct {
	// ViaArgv0 is true when invoked through the kubectl shim.
	ViaArgv0 bool
}

// PreRunHook runs after KUBECONFIG is set and before the kubectl command
// is constructed. Hooks must be cheap and only write to stderr.
type PreRunHook func(p home.Paths, args []string)

// PreRunHooks are executed in order on every kubectl-mode run.
var PreRunHooks []PreRunHook

// Run executes kubectl with args (without argv[0]) and returns only on
// success; kubectl errors terminate the process via util.CheckErr exactly
// like upstream.
func Run(args []string, opts Options) int {
	p, err := home.Resolve("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "오류: %v\n", err)
		return 1
	}

	if opts.ViaArgv0 && shim.CheckStale(p) {
		fmt.Fprintln(os.Stderr, shim.StaleMessage)
	}

	// 1) Upstream argv shape; kubectl internals and cobra read os.Args.
	os.Args = append([]string{"kubectl"}, args...)

	// dkctl writes only under its own home: keep kubectl's discovery and
	// HTTP cache out of ~/.kube/cache unless the user chose a location.
	if os.Getenv("KUBECACHEDIR") == "" {
		_ = os.Setenv("KUBECACHEDIR", p.KubeCacheDir())
	}

	// 2) KUBECONFIG chain (left alone when --kubeconfig is given).
	if err := ApplyKubeconfigChain(p, args); err != nil {
		fmt.Fprintf(os.Stderr, "경고: dkctl kubeconfig를 준비하지 못했습니다: %v\n", err)
	}

	for _, h := range PreRunHooks {
		h(p, args)
	}

	// 3) Same sequence as upstream cmd/kubectl/kubectl.go.
	_, _ = logs.GlogSetter(kcmd.GetLogVerbosity(os.Args))
	streams := genericiooptions.IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr}
	kc := kcmd.NewDefaultKubectlCommandWithArgs(kcmd.KubectlOptions{
		PluginHandler: NewPluginHandler(
			kcmd.NewDefaultPluginHandler(plugin.ValidPluginFilenamePrefixes),
			func() (string, error) { return shim.Ensure(p) },
		),
		Arguments: os.Args,
		ConfigFlags: genericclioptions.NewConfigFlags(true).
			WithDeprecatedPasswordFlag().
			WithDiscoveryBurst(300).
			WithDiscoveryQPS(50.0).
			WithWarningPrinter(streams),
		IOStreams: streams,
	})
	// kc.SetArgs is deliberately not called: kuberc alias handling rewrites
	// the args at construction time with rootCmd.SetArgs.
	if err := kcli.RunNoErrOutput(kc); err != nil {
		util.CheckErr(err)
	}
	return 0
}
