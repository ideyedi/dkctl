// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/ideyedi/dkctl/internal/awsprof"
	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/eksauth"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/logx"
	"github.com/ideyedi/dkctl/internal/standard"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

func init() {
	register(newUseCmd)
	register(newClustersCmd)
	register(newLoginCmd)
	authSubcommands = append(authSubcommands, newAuthProfilesCmd)
	ClusterCacheTargetsFunc = clusterCacheTargets
}

// standardLockWait is how long use/apply/tui wait for a running sync.
const standardLockWait = 30 * time.Second

// awsInstallHint is shown when the AWS CLI is needed but missing.
const awsInstallHint = "AWS CLI(aws)를 찾을 수 없습니다. SSO 로그인에는 AWS CLI v2가 필요합니다. 설치: https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html"

// interactivePreamble runs the start-up work of interactive commands:
// interrupted-sync recovery (6.2.6), the stale-sync notice (6.2.4, only when
// stale is true) and the kubeconfig command-path check (6.1.3).
func interactivePreamble(p home.Paths, stderr io.Writer, stale bool) {
	recoverStandard(p, stderr)
	if stale {
		if msg := standard.StaleWarning(p, time.Now()); msg != "" {
			fmt.Fprintln(stderr, msg)
		}
	}
	if exe, err := kubeconfig.ExecutableFunc(); err == nil {
		if recorded, mismatch := kubeconfig.CommandPathMismatch(p.Kubeconfig(), exe); mismatch {
			fmt.Fprintln(stderr, kubeconfig.CommandPathWarning(recorded, exe))
		}
	}
}

// recoverStandard runs the interrupted-sync recovery (6.2.6); its notices,
// including the 'dkctl config apply' advice after a rollback, go to stderr.
// A standard/.lock that is not a regular file is only logged: the
// commands that need the lock (sync, apply, use, tui auto-apply) report it
// as their error, so it is shown once and not on every other command.
func recoverStandard(p home.Paths, stderr io.Writer) {
	err := standard.Recover(p, stderr)
	switch {
	case err == nil:
	case errors.Is(err, standard.ErrLockFileNotRegular):
		logx.Info("standard recovery skipped", "err", err)
	default:
		fmt.Fprintf(stderr, "경고: 표준 설정 복구 실패: %v\n", err)
	}
}

// loadStandard loads the synced standard with the user configuration.
func loadStandard(p home.Paths) (*standard.Loaded, *userconfig.UserConfig, error) {
	ld, err := standard.LoadCurrent(p)
	if err != nil {
		return nil, nil, err
	}
	uc, err := userconfig.LoadFrom(p)
	if err != nil {
		return nil, nil, err
	}
	return ld, uc, nil
}

// findCluster returns the catalog entry or a usage error listing names.
func findCluster(cc *catalog.ClusterCatalog, name string) (*catalog.Cluster, error) {
	if c := cc.Find(name); c != nil {
		return c, nil
	}
	return nil, fmt.Errorf("카탈로그에 없는 클러스터입니다: %q. 사용 가능: %s", name, strings.Join(cc.Names(), ", "))
}

// lookupCluster is findCluster for `dkctl use`/`dkctl login`: when name is
// a context name (<cluster>-ro/-rw) of a catalog cluster, it suggests the
// right command.
func lookupCluster(cc *catalog.ClusterCatalog, name, command string) (*catalog.Cluster, error) {
	c, err := findCluster(cc, name)
	if err == nil {
		return c, nil
	}
	for _, m := range []catalog.Mode{catalog.RO, catalog.RW} {
		base, ok := strings.CutSuffix(name, "-"+string(m))
		if !ok || cc.Find(base) == nil {
			continue
		}
		hint := "dkctl " + command + " " + base
		if m == catalog.RW {
			hint += " --rw"
		}
		return nil, fmt.Errorf("%w. 컨텍스트 이름이 아니라 클러스터 이름을 지정하세요: %s", err, hint)
	}
	return nil, err
}

// clusterNameArgs requires exactly one cluster name, with a Korean usage
// error (cobra.ExactArgs prints "accepts 1 arg(s), received 0").
func clusterNameArgs(usage string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		switch {
		case len(args) == 0:
			return fmt.Errorf("클러스터 이름을 지정하세요: %s (목록: dkctl clusters)", usage)
		case len(args) > 1:
			return fmt.Errorf("클러스터 이름은 하나만 지정하세요: %s (받은 인자: %s)", usage, strings.Join(args, " "))
		}
		return nil
	}
}

// accountMismatchWarning is the stderr line when the authenticated AWS
// account is not the catalog account of the cluster ("" when they match
// or either is unknown).
func accountMismatchWarning(c *catalog.Cluster, account string) string {
	if c == nil || c.AccountID == "" || account == "" || c.AccountID == account {
		return ""
	}
	return fmt.Sprintf("경고: 클러스터 %s의 계정(%s)과 인증된 계정(%s)이 다릅니다. 프로필 설정을 확인하세요.", c.Name, c.AccountID, account)
}

// badFlagValue is the error for a flag value outside its allowed set,
// in the wording of the other flag errors, with the --help hint.
func badFlagValue(cmd *cobra.Command, flag, value, allowed string) error {
	return fmt.Errorf("%s 플래그 값이 올바르지 않습니다: %q (%s 중 하나를 지정하세요). '%s --help'로 사용법을 확인하세요", flag, value, allowed, cmd.CommandPath())
}

func modeOf(rw bool) catalog.Mode {
	if rw {
		return catalog.RW
	}
	return catalog.RO
}

// clusterArg completes cluster names from the synced catalog.
func clusterArg(app *App) cobra.CompletionFunc {
	return func(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		p, err := app.Paths()
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		ld, err := standard.LoadCurrent(p)
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return ld.Catalog.Names(), cobra.ShellCompDirectiveNoFileComp
	}
}

// ---- dkctl use ----

func newUseCmd(app *App) *cobra.Command {
	var rw bool
	cmd := &cobra.Command{
		Use:   "use <cluster> [--rw]",
		Short: "current-context를 클러스터의 ro(기본) 또는 rw 컨텍스트로 바꿉니다",
		Example: `  dkctl use alpha        # alpha-ro(읽기전용)로 전환
  dkctl use alpha --rw   # alpha-rw(쓰기 권한)로 전환
  dkctl clusters         # 사용할 수 있는 클러스터 목록`,
		Args:              clusterNameArgs("dkctl use <cluster> [--rw]"),
		ValidArgsFunction: clusterArg(app),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			interactivePreamble(p, app.ErrOut, true)
			ld, uc, err := loadStandard(p)
			if err != nil {
				return err
			}
			c, err := lookupCluster(ld.Catalog, args[0], "use")
			if err != nil {
				return Exit(1, err)
			}
			mode := modeOf(rw)
			if rw && !c.HasRW() {
				return Exit(1, fmt.Errorf("클러스터 %q에는 쓰기(rw) 권한이 정의되어 있지 않습니다", c.Name))
			}
			profile, err := uc.ResolveProfile(*c, mode)
			if err != nil {
				return Exit(1, err)
			}
			ctxName := kubeconfig.ContextName(c.Name, mode)

			// Says so on stderr when it has to wait for a sync/apply.
			l, err := standard.LockNotify(p, standardLockWait, app.ErrOut)
			if err != nil {
				return Exit(1, standard.LockError(err))
			}
			defer l.Unlock()
			if err := setCurrentContext(p.Kubeconfig(), ctxName); err != nil {
				return Exit(1, err)
			}
			if rw {
				fmt.Fprintf(app.ErrOut, "[주의] 쓰기 권한 컨텍스트로 전환했습니다: %s (AWS 프로필 %s). 읽기전용으로 돌아가려면 'dkctl use %s'\n", ctxName, profile, c.Name)
			} else {
				fmt.Fprintf(app.Out, "현재 컨텍스트: %s (읽기전용, AWS 프로필 %s)\n", ctxName, profile)
			}
			if rp, err := resolvedProfiles(uc, *c); err == nil {
				if msg, same := userconfig.SameProfileWarning(c.Name, rp); same {
					fmt.Fprintln(app.ErrOut, msg)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&rw, "rw", false, "쓰기 권한 컨텍스트(<cluster>-rw)로 전환")
	return cmd
}

func resolvedProfiles(uc *userconfig.UserConfig, c catalog.Cluster) (catalog.ResolvedProfiles, error) {
	var rp catalog.ResolvedProfiles
	var err error
	if rp.RO, err = uc.ResolveProfile(c, catalog.RO); err != nil {
		return rp, err
	}
	if c.HasRW() {
		if rp.RW, err = uc.ResolveProfile(c, catalog.RW); err != nil {
			return rp, err
		}
	}
	return rp, nil
}

// setCurrentContext updates current-context in the dkctl kubeconfig (the
// first file of the chain, so the merged current-context follows it).
func setCurrentContext(path, ctxName string) error {
	errUnchanged := errors.New("unchanged")
	err := kubeconfig.Update(path, func(existing []byte) ([]byte, error) {
		if existing == nil {
			return nil, fmt.Errorf("dkctl kubeconfig가 없습니다(%s). 'dkctl config apply'를 실행하세요", path)
		}
		cfg, err := clientcmd.Load(existing)
		if err != nil {
			return nil, fmt.Errorf("dkctl kubeconfig를 해석할 수 없습니다: %w. %s", err, kubeconfig.RecoveryHint(path))
		}
		if _, ok := cfg.Contexts[ctxName]; !ok {
			return nil, fmt.Errorf("dkctl kubeconfig에 이 컨텍스트가 없습니다: %q. 'dkctl config apply'를 실행하세요", ctxName)
		}
		if cfg.CurrentContext == ctxName {
			return nil, errUnchanged
		}
		cfg.CurrentContext = ctxName
		return clientcmd.Write(*cfg)
	})
	if errors.Is(err, errUnchanged) {
		return nil
	}
	return err
}

// ---- dkctl clusters ----

type clusterRow struct {
	Name      string `json:"name"`
	Region    string `json:"region"`
	Account   string `json:"accountId"`
	ROProfile string `json:"roProfile"`
	RWProfile string `json:"rwProfile,omitempty"`
	Current   string `json:"current,omitempty"`
}

func newClustersCmd(app *App) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "clusters [-o table|json]",
		Short: "표준 설정의 클러스터 목록을 출력합니다",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if output != "table" && output != "json" {
				return Exit(1, badFlagValue(cmd, "-o", output, "table, json"))
			}
			p, err := app.Paths()
			if err != nil {
				return err
			}
			interactivePreamble(p, app.ErrOut, true)
			ld, uc, err := loadStandard(p)
			if err != nil {
				return err
			}
			active, _ := kubeconfig.ActiveContext(chainFiles(p, nil), "")
			var rows []clusterRow
			var warnings []string
			for _, c := range ld.Catalog.Clusters {
				rp, err := resolvedProfiles(uc, c)
				if err != nil {
					return Exit(1, err)
				}
				r := clusterRow{Name: c.Name, Region: c.Region, Account: c.AccountID, ROProfile: rp.RO, RWProfile: rp.RW}
				if active.Dkctl {
					switch active.Context {
					case kubeconfig.ContextName(c.Name, catalog.RO):
						r.Current = "ro"
					case kubeconfig.ContextName(c.Name, catalog.RW):
						r.Current = "rw"
					}
				}
				if msg, same := userconfig.SameProfileWarning(c.Name, rp); same {
					warnings = append(warnings, msg)
				}
				rows = append(rows, r)
			}
			if output == "json" {
				enc := json.NewEncoder(app.Out)
				enc.SetIndent("", "  ")
				if rows == nil {
					rows = []clusterRow{}
				}
				if err := enc.Encode(rows); err != nil {
					return err
				}
			} else {
				tw := tabwriter.NewWriter(app.Out, 0, 4, 2, ' ', 0)
				fmt.Fprintln(tw, "NAME\tREGION\tACCOUNT\tRO-PROFILE\tRW-PROFILE\tCURRENT")
				for _, r := range rows {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, r.Region, r.Account, r.ROProfile, dash(r.RWProfile), r.Current)
				}
				if err := tw.Flush(); err != nil {
					return err
				}
			}
			for _, w := range warnings {
				fmt.Fprintln(app.ErrOut, w)
			}
			if active.RW {
				fmt.Fprintf(app.ErrOut, "[주의] 쓰기 권한 컨텍스트 유지 중: %s\n", active.Context)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "table", "출력 형식: table|json")
	return cmd
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// ---- dkctl login ----

// lookPath finds the aws CLI (replaceable in tests).
var lookPath = exec.LookPath

func newLoginCmd(app *App) *cobra.Command {
	var rw bool
	cmd := &cobra.Command{
		Use:   "login <cluster> [--rw]",
		Short: "SSO 로그인(aws sso login 위임) 또는 MFA 자격증명 발급 후 토큰을 미리 받습니다",
		Example: `  dkctl login alpha        # alpha-ro 프로필로 로그인
  dkctl login alpha --rw   # alpha-rw 프로필로 로그인`,
		Args:              clusterNameArgs("dkctl login <cluster> [--rw]"),
		ValidArgsFunction: clusterArg(app),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			interactivePreamble(p, app.ErrOut, false)
			ld, uc, err := loadStandard(p)
			if err != nil {
				return err
			}
			c, err := lookupCluster(ld.Catalog, args[0], "login")
			if err != nil {
				return Exit(1, err)
			}
			mode := modeOf(rw)
			if rw && !c.HasRW() {
				return Exit(1, fmt.Errorf("클러스터 %q에는 쓰기(rw) 권한이 정의되어 있지 않습니다", c.Name))
			}
			profile, err := uc.ResolveProfile(*c, mode)
			if err != nil {
				return Exit(1, err)
			}
			// Login: without a terminal, the MFA error must not send the
			// user back to this very command.
			req := eksauth.Request{EKSName: c.EKSName, Region: c.Region, Profile: profile, Cluster: c.Name, RW: rw, Login: true}
			iss := newIssuer(p, app.ErrOut)
			iss.Stdin = app.In
			res, err := iss.ResolveProfile(profile)
			if err != nil {
				return Exit(1, err)
			}
			ctx := context.Background()
			switch res.Kind {
			case awsprof.KindSSO:
				awsBin, err := lookPath("aws")
				if err != nil {
					return Exit(1, errors.New(awsInstallHint))
				}
				sso := exec.CommandContext(ctx, awsBin, res.SSOLoginArgs()...) //nolint:gosec // fixed binary, args from the user's AWS config
				sso.Stdin, sso.Stdout, sso.Stderr = app.In, app.Out, app.ErrOut
				if err := sso.Run(); err != nil {
					return Exit(1, fmt.Errorf("'aws %s' 실패: %w", strings.Join(res.SSOLoginArgs(), " "), err))
				}
			case awsprof.KindAssumeRoleMFA:
				if _, _, err := iss.Credentials(ctx, req, true); err != nil {
					return Exit(1, err)
				}
			}
			// A new token from the new credentials, not the one cached
			// from the previous session (6.1.8).
			fresh := req
			fresh.Force = true
			if _, err := iss.Token(ctx, fresh); err != nil {
				return Exit(1, err)
			}
			id, err := iss.CallerIdentity(ctx, req)
			if err != nil {
				return Exit(1, err)
			}
			fmt.Fprintf(app.Out, "로그인 완료: %s (프로필 %s)\n%s\n", kubeconfig.ContextName(c.Name, mode), profile, aws.ToString(id.Arn))
			if w := accountMismatchWarning(c, aws.ToString(id.Account)); w != "" {
				fmt.Fprintln(app.ErrOut, w)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&rw, "rw", false, "쓰기(rw) 프로필로 로그인")
	return cmd
}

// ---- dkctl auth profiles ----

type profileRow struct {
	Profile  string   `json:"profile"`
	Usage    []string `json:"usage"`
	Exists   bool     `json:"exists"`
	Kind     string   `json:"kind,omitempty"`
	Problem  string   `json:"problem,omitempty"`
	Clusters []string `json:"-"`
}

func newAuthProfilesCmd(app *App) *cobra.Command {
	var example bool
	cmd := &cobra.Command{
		Use:   "profiles [--example]",
		Short: "카탈로그가 요구하는 AWS 프로필이 AWS 설정 파일에 있는지와 그 유형을 점검합니다",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			interactivePreamble(p, app.ErrOut, false)
			ld, uc, err := loadStandard(p)
			if err != nil {
				return err
			}
			if example {
				data, err := os.ReadFile(filepath.Join(ld.Dir, "aws", "config.example"))
				if err != nil {
					return Exit(1, fmt.Errorf("표준 설정에 aws/config.example이 없습니다"))
				}
				_, err = app.Out.Write(data)
				return err
			}
			rows, err := requiredProfiles(ld.Catalog, uc)
			if err != nil {
				return Exit(1, err)
			}
			tw := tabwriter.NewWriter(app.Out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "PROFILE\tUSED-BY\tEXISTS\tKIND")
			missing, broken := 0, 0
			for _, r := range rows {
				exists := "yes"
				if !r.Exists {
					exists = "no"
					missing++
				}
				kind := r.Kind
				if r.Problem != "" {
					kind = "오류: " + r.Problem
					broken++
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Profile, strings.Join(r.Usage, ","), exists, dash(kind))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if missing > 0 {
				f := awsprof.DefaultFiles()
				fmt.Fprintf(app.ErrOut, "AWS 설정 파일에 없는 프로필이 %d개 있습니다(확인한 파일: %s, %s). 'dkctl auth profiles --example'로 예시를 확인하세요.\n", missing, f.Config, f.Credentials)
			}
			if broken > 0 {
				fmt.Fprintf(app.ErrOut, "사용할 수 없는 프로필이 %d개 있습니다. KIND 열의 오류를 확인하세요.\n", broken)
			}
			if missing > 0 || broken > 0 {
				return Exit(1, nil)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&example, "example", false, "표준 저장소의 aws/config.example을 출력")
	return cmd
}

// requiredProfiles lists the AWS profiles the catalog (after user
// overrides) needs, with their presence and kind in the AWS config files.
func requiredProfiles(cc *catalog.ClusterCatalog, uc *userconfig.UserConfig) ([]profileRow, error) {
	set, err := awsprof.LoadDefault()
	if err != nil {
		return nil, err
	}
	byName := map[string]*profileRow{}
	add := func(profile, usage string) {
		r := byName[profile]
		if r == nil {
			r = &profileRow{Profile: profile}
			byName[profile] = r
		}
		r.Usage = append(r.Usage, usage)
	}
	for _, c := range cc.Clusters {
		rp, err := resolvedProfiles(uc, c)
		if err != nil {
			return nil, err
		}
		add(rp.RO, kubeconfig.ContextName(c.Name, catalog.RO))
		if rp.RW != "" {
			add(rp.RW, kubeconfig.ContextName(c.Name, catalog.RW))
		}
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	rows := make([]profileRow, 0, len(names))
	for _, n := range names {
		r := byName[n]
		r.Exists = set.Exists(n)
		if r.Exists {
			if res, err := set.Resolve(n); err != nil {
				r.Problem = err.Error()
			} else {
				r.Kind = string(res.Kind)
			}
		}
		rows = append(rows, *r)
	}
	return rows, nil
}

// clusterCacheTargets implements `dkctl cache clear --cluster`.
func clusterCacheTargets(app *App, cluster string) ([]eksauth.CacheTarget, error) {
	p, err := app.Paths()
	if err != nil {
		return nil, err
	}
	ld, uc, err := loadStandard(p)
	if err != nil {
		return nil, err
	}
	c, err := findCluster(ld.Catalog, cluster)
	if err != nil {
		return nil, err
	}
	rp, err := resolvedProfiles(uc, *c)
	if err != nil {
		return nil, err
	}
	targets := []eksauth.CacheTarget{{Profile: rp.RO, EKSName: c.EKSName, Region: c.Region}}
	if rp.RW != "" {
		targets = append(targets, eksauth.CacheTarget{Profile: rp.RW, EKSName: c.EKSName, Region: c.Region})
	}
	return targets, nil
}
