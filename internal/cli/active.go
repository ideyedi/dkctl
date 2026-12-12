// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"github.com/ideyedi/dkctl/internal/eksauth"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/kubectlx"
)

func init() {
	kubectlx.PreRunHooks = append(kubectlx.PreRunHooks, kubectlRWIndicator)
}

// stderrIsTerminal is replaceable in tests.
var stderrIsTerminal = func() bool { return term.IsTerminal(int(os.Stderr.Fd())) }

// chainFiles returns the kubeconfig files kubectl/k9s use for args, exactly
// as kubectlx.ApplyKubeconfigChain would set them up (5.5.3): the
// --kubeconfig value if given; in passthrough mode the user's KUBECONFIG
// or ~/.kube/config, without the dkctl kubeconfig; otherwise the chain
// with the dkctl kubeconfig first. It is correct both in plain dkctl
// commands (KUBECONFIG is the user's shell value) and after the chain has
// been applied (ChainValue does not duplicate the dkctl kubeconfig).
func chainFiles(p home.Paths, args []string) []string {
	if v := flagValue(args, "--kubeconfig"); v != "" {
		return []string{v}
	}
	if os.Getenv(kubectlx.EnvKubeconfigMode) == "passthrough" {
		if v := os.Getenv("KUBECONFIG"); v != "" {
			return filepath.SplitList(v)
		}
		if uh := home.UserHome(); uh != "" {
			return []string{filepath.Join(uh, ".kube", "config")}
		}
		return nil
	}
	return filepath.SplitList(kubectlx.ChainValue(p, os.Getenv("KUBECONFIG")))
}

// flagValue returns the value of a long flag ("--name v" or "--name=v")
// before any "--".
func flagValue(args []string, name string) string {
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v
		}
	}
	return ""
}

// kubectlRWIndicator prints "[rw] <context>" when the effective context is a
// dkctl rw context and stderr is a terminal (6.1.7). It never blocks.
func kubectlRWIndicator(p home.Paths, args []string) {
	if !stderrIsTerminal() {
		return
	}
	a, err := kubeconfig.ActiveContext(chainFiles(p, args), flagValue(args, "--context"))
	if err != nil || !a.RW {
		return
	}
	fmt.Fprintf(os.Stderr, "[rw] %s\n", a.Context)
}

// execTarget is what `dkctl eks token` is called with for a dkctl context.
type execTarget struct {
	Cluster string
	eksauth.Request
}

// contextTarget reads the exec arguments of a dkctl-owned context.
func contextTarget(files []string, ctxName string) (*execTarget, error) {
	cfg, err := kubeconfig.LoadMerged(files)
	if err != nil {
		return nil, err
	}
	if ctxName == "" {
		ctxName = cfg.CurrentContext
	}
	if ctxName == "" {
		return nil, fmt.Errorf("current-context가 없습니다. 'dkctl use <cluster>'로 선택하세요")
	}
	if !kubeconfig.IsDkctlContext(cfg, ctxName) {
		return nil, fmt.Errorf("컨텍스트 %q는 dkctl이 만든 컨텍스트가 아닙니다", ctxName)
	}
	kctx := cfg.Contexts[ctxName]
	ai := cfg.AuthInfos[kctx.AuthInfo]
	if ai == nil || ai.Exec == nil {
		return nil, fmt.Errorf("컨텍스트 %q에 exec 설정이 없습니다. 'dkctl config apply'를 실행하세요", ctxName)
	}
	t := &execTarget{
		Request: eksauth.Request{
			EKSName: flagValue(ai.Exec.Args, "--cluster-name"),
			Region:  flagValue(ai.Exec.Args, "--region"),
			Profile: flagValue(ai.Exec.Args, "--profile"),
		},
	}
	t.Cluster = strings.TrimSuffix(strings.TrimSuffix(ctxName, "-ro"), "-rw")
	t.Request.Cluster = t.Cluster
	if t.EKSName == "" || t.Region == "" || t.Profile == "" {
		return nil, fmt.Errorf("컨텍스트 %q의 exec 인자가 불완전합니다. 'dkctl config apply'를 실행하세요", ctxName)
	}
	return t, nil
}

// newIssuer returns an interactive token issuer for CLI commands.
func newIssuer(p home.Paths, stderr io.Writer) *eksauth.Issuer {
	return &eksauth.Issuer{Paths: p, Stderr: stderr}
}

// preAuth obtains (and caches) a token for a dkctl context before k9s
// starts, so MFA/SSO prompts happen outside the TUI (6.3 step 4).
func preAuth(p home.Paths, stderr io.Writer, files []string, ctxName string) error {
	t, err := contextTarget(files, ctxName)
	if err != nil {
		return err
	}
	_, err = newIssuer(p, stderr).Token(context.Background(), t.Request)
	return err
}

// effectiveContext implements tui.Hooks.EffectiveContext.
func effectiveContext(p home.Paths, args []string) (string, bool, bool, error) {
	a, err := kubeconfig.ActiveContext(chainFiles(p, args), flagValue(args, "--context"))
	if err != nil {
		return "", false, false, err
	}
	return a.Context, a.Dkctl, a.RW, nil
}
