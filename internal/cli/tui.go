// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/logx"
	"github.com/ideyedi/dkctl/internal/tui"
)

func init() { register(newTUICmd) }

// tuiAutoApply is set by the standard-config wiring (6.3 step 2).
var tuiAutoApply func(p home.Paths, k9sDir string) (bool, error)

// tuiProbeTimeout bounds the API server credential check before k9s starts.
var tuiProbeTimeout = 5 * time.Second

func newTUICmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "tui [k9s 인자...]",
		Short: "k9s(포크)를 실행합니다. 인자는 모두 k9s로 넘어갑니다",
		Long: `k9s 포크를 전용 설정 디렉터리(~/.dkctl/k9s)와 dkctl kubeconfig로 실행합니다.
k9s 도움말은 'dkctl tui --help'로 봅니다.

dkctl 전용 플래그:
  --dkctl-k9s-dir <dir>   다른 k9s 설정 디렉터리를 씁니다(K9S_CONFIG_DIR).
                          dkctl이 이 디렉터리를 관리합니다: config.yaml의 강제 키를 다시 쓰고
                          표준 k9s 설정을 렌더링합니다. 개인 k9s 설정 디렉터리(~/.config/k9s 등,
                          K9S_CONFIG_DIR에 설정한 디렉터리)와 홈·dkctl 홈, 사용자 데이터·상태·캐시
                          루트(~/.local/share, ~/.cache, ~/Library/Application Support 등)와
                          그 상위 디렉터리는 쓸 수 없습니다. dkctl 홈 안에서는 기본 k9s 디렉터리와 새(비어 있거나
                          dkctl이 관리하는) 디렉터리만 쓸 수 있습니다.
                          'dkctl config apply --k9s-dir'에도 같은 규칙이 적용됩니다.

dkctl 컨텍스트로 시작하면 k9s를 띄우기 전에 EKS 토큰을 발급하고(MFA/SSO 안내),
API 서버가 인증을 거부하면(401/403) k9s를 띄우지 않고 종료 코드 1로 끝납니다.
k9s 안에서 실패한 인증 오류는 ~/.dkctl/logs/k9s/에 기록됩니다.`,
		Example: `  dkctl tui                          # current-context로 시작
  dkctl tui --context <cluster>-ro   # 다른 컨텍스트
  dkctl tui -c pods                  # pods 화면으로 시작
  dkctl tui info                     # 설정·로그 경로 출력`,
		DisableFlagParsing: true,
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return tuiComplete(app, args, toComplete)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			g, rest, err := StripGlobalFlags(args)
			if err != nil {
				return err
			}
			if err := app.applyStripped(g); err != nil {
				return err
			}
			p, err := app.Paths()
			if err != nil {
				return err
			}
			hooks := tui.Hooks{
				EffectiveContext: effectiveContext,
				PreAuth: func(p home.Paths, k9sArgs []string, name string) error {
					return preAuth(p, app.ErrOut, chainFiles(p, k9sArgs), name)
				},
				LookupContext: tuiLookupContext,
				ProbeAuth:     tuiProbeAuth,
				AutoApply:     tuiAutoApply,
				Stdout:        app.Out,
				Stderr:        app.ErrOut,
			}
			code := tui.Run(p, rest, hooks)
			if code != 0 {
				os.Exit(code)
			}
			return nil
		},
	}
}

// tuiComplete completes `dkctl tui`: the k9s subcommands that need no
// cluster, context names after --context, directories after
// --dkctl-k9s-dir and --home, log levels after --log-level and files after
// k9s path flags. --home and --log-level are dkctl flags only while every
// earlier argument is one too (as StripGlobalFlags takes them). Other k9s flags that take a value (-n, -c, --cluster, ...)
// get no suggestions. A value typed as "--flag=value" is completed like
// "--flag value" (the shell scripts add the "--flag=" prefix back).
func tuiComplete(app *App, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	flag, value, typed := "", toComplete, args
	if name, v, ok := strings.Cut(toComplete, "="); ok && strings.HasPrefix(name, "--") {
		flag, value = name, v
	} else if n := len(args); n > 0 && !tuiAfterDoubleDash(args[:n-1]) && tuiGlobalPrefix(args[:n-1]) <= n-1 {
		// The last arg is a flag unless it is the value of a leading
		// --home/--log-level.
		flag, typed = args[n-1], args[:n-1]
	}
	if (flag == "--home" || flag == "--log-level") && tuiGlobalPrefix(typed) != len(typed) {
		// StripGlobalFlags takes dkctl global flags only before the first
		// k9s argument; here the flag would go to k9s, which rejects it.
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	switch {
	case flag == "":
	case flag == "--context":
		return tuiCompleteContexts(app, typed, value)
	case flag == tui.FlagK9sDir || flag == "--screen-dump-dir" || flag == "--home":
		return nil, cobra.ShellCompDirectiveFilterDirs
	case flag == "--log-level":
		return tuiPrefixed([]string{"error", "warn", "info", "debug"}, value), cobra.ShellCompDirectiveNoFileComp
	case tuiPathFlags[flag]:
		return nil, cobra.ShellCompDirectiveDefault
	case tui.IsK9sValueFlag(flag) || value != toComplete:
		// Another value flag, or "--unknown=<TAB>".
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	if strings.HasPrefix(toComplete, "-") || tuiHasPositional(args) {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	subs := []string{"info\tk9s 설정·로그 경로 출력", "version\tk9s 버전 출력", "help\tk9s 도움말"}
	return tuiPrefixed(subs, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// tuiPrefixed returns the candidates that start with prefix.
func tuiPrefixed(candidates []string, prefix string) []string {
	var out []string
	for _, c := range candidates {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// tuiAfterDoubleDash reports whether args contain "--": everything after it
// is positional, not a flag.
func tuiAfterDoubleDash(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return true
		}
	}
	return false
}

// tuiPathFlags are k9s flags whose value is a file path.
var tuiPathFlags = map[string]bool{
	"--kubeconfig": true, "--logFile": true,
	"--certificate-authority": true, "--client-key": true, "--client-certificate": true,
}

// tuiGlobalPrefix returns the number of leading args that StripGlobalFlags
// takes as dkctl global flags (--home, --log-level and their values). It
// may exceed len(args) when the last flag still lacks its value.
func tuiGlobalPrefix(args []string) int {
	i := 0
	for i < len(args) {
		switch a := args[i]; {
		case a == "--home" || a == "--log-level":
			i += 2
		case strings.HasPrefix(a, "--home=") || strings.HasPrefix(a, "--log-level="):
			i++
		default:
			return i
		}
	}
	return i
}

// tuiHasPositional reports whether args (already typed) contain a k9s
// positional argument, skipping the leading dkctl global flags and flag
// values.
func tuiHasPositional(args []string) bool {
	for i := tuiGlobalPrefix(args); i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return i+1 < len(args)
		}
		if !strings.HasPrefix(a, "-") {
			return true
		}
		if !strings.Contains(a, "=") && (tui.IsK9sValueFlag(a) || a == tui.FlagK9sDir) {
			i++
		}
	}
	return false
}

// tuiCompleteContexts returns the context names of the kubeconfig chain
// (or the --kubeconfig file in args) that start with toComplete.
func tuiCompleteContexts(app *App, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	g, rest, err := StripGlobalFlags(args)
	if err != nil || app.applyStripped(g) != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	p, err := app.Paths()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names, _ := kubeconfig.ContextNames(chainFiles(p, rest))
	var out []string
	for n := range names {
		if strings.HasPrefix(n, toComplete) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, cobra.ShellCompDirectiveNoFileComp
}

// tuiLookupContext implements tui.Hooks.LookupContext. A --kubeconfig file
// that does not exist is reported as such (client-go would skip it and the
// context would look undefined).
func tuiLookupContext(p home.Paths, args []string, name string) (string, error) {
	if kc := flagValue(args, "--kubeconfig"); kc != "" {
		if _, err := os.Stat(kc); errors.Is(err, fs.ErrNotExist) {
			return "", &tui.KubeconfigNotFoundError{Path: kc}
		}
	}
	if name == "" {
		return "", nil
	}
	cfg, err := kubeconfig.LoadMerged(chainFiles(p, args))
	if err != nil {
		return "", err
	}
	kctx := cfg.Contexts[name]
	if kctx == nil {
		names := make([]string, 0, len(cfg.Contexts))
		for n := range cfg.Contexts {
			names = append(names, n)
		}
		sort.Strings(names)
		return "", &tui.ContextNotFoundError{Name: name, Available: names, Kubeconfig: flagValue(args, "--kubeconfig")}
	}
	if c := cfg.Clusters[kctx.Cluster]; c != nil {
		return c.Server, nil
	}
	return "", nil
}

// tuiProbeAuth implements tui.Hooks.ProbeAuth: GET /version with the rest
// config k9s will use for the context.
func tuiProbeAuth(p home.Paths, args []string, name string) int {
	rules := &clientcmd.ClientConfigLoadingRules{Precedence: chainFiles(p, args)}
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules,
		&clientcmd.ConfigOverrides{CurrentContext: name}).ClientConfig()
	if err != nil {
		logx.Debug("auth probe: client config", "context", name, "error", err)
		return 0
	}
	cfg.Timeout = tuiProbeTimeout
	dc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		logx.Debug("auth probe: client", "context", name, "error", err)
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), tuiProbeTimeout)
	defer cancel()
	err = dc.RESTClient().Get().AbsPath("/version").Do(ctx).Error()
	switch {
	case err == nil:
		return 0
	case apierrors.IsUnauthorized(err):
		return 401
	case apierrors.IsForbidden(err):
		return 403
	default:
		logx.Debug("auth probe", "context", name, "error", err)
		return 0
	}
}
