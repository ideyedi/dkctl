// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/term"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/eksauth"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/kubectlx"
)

func init() {
	kubectlx.PreRunHooks = append(kubectlx.PreRunHooks, kubectlRWIndicator)
	kubectlx.FatalHooks = append(kubectlx.FatalHooks, kubectlMissingExecHint)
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
	if kubectlx.Passthrough() {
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

// kubectlSelection loads the kubeconfig kubectl uses and returns the
// effective context name and user (AuthInfo) name.
func kubectlSelection(p home.Paths, args []string, eff kubectlx.Effective) (*clientcmdapi.Config, string, string, error) {
	files := chainFiles(p, args)
	if eff.Kubeconfig != "" {
		files = []string{eff.Kubeconfig}
	}
	cfg, err := kubeconfig.LoadMerged(files)
	if err != nil {
		return nil, "", "", err
	}
	ctxName := eff.Context
	if ctxName == "" {
		ctxName = cfg.CurrentContext
	}
	user := eff.User
	if user == "" {
		if c := cfg.Contexts[ctxName]; c != nil {
			user = c.AuthInfo
		}
	}
	return cfg, ctxName, user, nil
}

// kubectlRWIndicator prints "[rw] <context>" when kubectl will use dkctl rw
// credentials (user dkctl-*-rw) and stderr is a terminal (6.1.7). The
// context and user are kubectl's effective ones, after kuberc aliases and
// defaults and a --user override. It loads only the kubeconfig and never
// blocks.
func kubectlRWIndicator(p home.Paths, args []string, eff kubectlx.Effective) {
	if !stderrIsTerminal() {
		return
	}
	cfg, ctxName, user, err := kubectlSelection(p, args, eff)
	if err != nil || cfg.AuthInfos[user] == nil || !isDkctlRWUser(user) {
		return
	}
	label := ctxName
	if eff.User != "" {
		label = strings.TrimSpace(fmt.Sprintf("%s (user %s)", ctxName, user))
	}
	fmt.Fprintf(os.Stderr, "[rw] %s\n", label)
}

// isDkctlRWUser reports whether user is a dkctl rw user entry (dkctl-*-rw).
func isDkctlRWUser(user string) bool {
	return kubeconfig.IsOwnedName(user) && strings.HasSuffix(user, "-"+string(catalog.RW))
}

// missingExecHint is printed when a dkctl user's exec command is missing
// (the dkctl binary was moved, or upgraded to another path).
const missingExecHint = "dkctl kubeconfig의 실행 파일이 없습니다. 설치 위치를 옮겼거나 업그레이드했다면 'dkctl config apply'를 실행하세요"

// isMissingExecMessage reports whether a kubectl error message says that the
// exec credential command does not exist: an absolute path that is gone
// (Unix: fork/exec ... no such file or directory) or a command that is not
// found (Windows and PATH lookups: "exec: executable X not found").
func isMissingExecMessage(msg string) bool {
	if !strings.Contains(msg, "getting credentials: exec:") {
		return false
	}
	return strings.Contains(msg, "no such file or directory") ||
		strings.Contains(msg, "cannot find the file") ||
		execNotFoundRe.MatchString(msg)
}

// execNotFoundRe matches client-go's message for an exec.Error (and not
// "exec: executable X failed with exit code N").
var execNotFoundRe = regexp.MustCompile(`getting credentials: exec: executable .+ not found`)

// kubectlMissingExecHint adds missingExecHint to a fatal kubectl error when
// the exec command of a dkctl user is missing. It runs only on the failure
// path, so the success path stays free of extra checks (6.1.3, 6.1.7).
func kubectlMissingExecHint(p home.Paths, args []string, eff kubectlx.Effective, msg string) string {
	if !isMissingExecMessage(msg) {
		return ""
	}
	_, _, user, err := kubectlSelection(p, args, eff)
	if err != nil || !kubeconfig.IsOwnedName(user) {
		return ""
	}
	return missingExecHint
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
	if _, ok := cfg.Contexts[ctxName]; !ok {
		return nil, missingContextError(cfg, ctxName)
	}
	if !kubeconfig.IsDkctlContext(cfg, ctxName) {
		return nil, fmt.Errorf("dkctl이 만든 컨텍스트가 아닙니다: %q", ctxName)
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
	// An rw context's login hint is 'dkctl login <cluster> --rw': without
	// --rw the suggested login would refresh the ro profile.
	t.RW = kubeconfig.IsDkctlRWContext(cfg, ctxName)
	if t.EKSName == "" || t.Region == "" || t.Profile == "" {
		return nil, fmt.Errorf("컨텍스트 %q의 exec 인자가 불완전합니다. 'dkctl config apply'를 실행하세요", ctxName)
	}
	return t, nil
}

// missingContextError reports a context that is not in the kubeconfig and
// lists the dkctl contexts that are.
func missingContextError(cfg *clientcmdapi.Config, ctxName string) error {
	var names []string
	for n := range cfg.Contexts {
		if kubeconfig.IsDkctlContext(cfg, n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("kubeconfig에 없는 컨텍스트입니다: %q. dkctl 컨텍스트도 아직 없습니다. 'dkctl config sync'를 실행하세요", ctxName)
	}
	sort.Strings(names)
	return fmt.Errorf("kubeconfig에 없는 컨텍스트입니다: %q. 사용 가능한 dkctl 컨텍스트: %s ('dkctl clusters')", ctxName, strings.Join(names, ", "))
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
