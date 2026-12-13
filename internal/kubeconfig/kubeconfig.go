// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package kubeconfig generates the dedicated dkctl kubeconfig
// (~/.dkctl/kubeconfig) from the cluster catalog, preserving user entries,
// namespaces and the current context.
package kubeconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
)

// Names and constants of generated entries.
const (
	// Prefix marks dkctl-owned clusters and users.
	Prefix = "dkctl-"
	// ExecAPIVersion is the exec credential API version.
	ExecAPIVersion = "client.authentication.k8s.io/v1"
	// InstallHint is shown by client-go when the exec command is missing.
	InstallHint = "dkctl이 필요합니다. 설치 안내: https://github.com/ideyedi/dkctl/blob/main/docs/user-guide.md"
)

// ClusterName is the kubeconfig cluster entry name for a catalog cluster.
func ClusterName(cluster string) string { return Prefix + cluster }

// UserName is the kubeconfig user entry name for a cluster and mode.
func UserName(cluster string, m catalog.Mode) string { return Prefix + cluster + "-" + string(m) }

// ContextName is the context name for a cluster and mode.
func ContextName(cluster string, m catalog.Mode) string { return cluster + "-" + string(m) }

// ExecutableFunc returns the absolute, symlink-resolved dkctl executable
// used as the exec command. Tests may replace it.
var ExecutableFunc = func() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	self, err = filepath.EvalSymlinks(self)
	if err != nil {
		return "", err
	}
	return filepath.Abs(self)
}

// Input is everything Generate needs.
type Input struct {
	Catalog *catalog.ClusterCatalog
	// Profiles maps cluster name to its resolved AWS profiles.
	Profiles map[string]catalog.ResolvedProfiles
	// Executable is the absolute dkctl path for exec.command.
	Executable string
	// Home is the absolute dkctl home put into exec.env DKCTL_HOME.
	Home string
	// Existing is the current dkctl kubeconfig content (may be empty).
	Existing []byte
	// UserContexts are the context names defined in the user's KUBECONFIG
	// files (excluding the dkctl kubeconfig).
	UserContexts map[string]bool
	// UserContextsUnknown is set when some user kubeconfig files could not
	// be read, so UserContexts may be incomplete. A non-empty
	// current-context that is not a dkctl kubeconfig context is then kept
	// instead of being reset (it may name a context of the unreadable file).
	UserContextsUnknown bool
}

// Result is the generated kubeconfig.
type Result struct {
	Data   []byte
	Config *clientcmdapi.Config
	// Warnings are printed to stderr (e.g. name collisions).
	Warnings []string
	// Notices are informational stderr lines (e.g. current-context reset).
	Notices []string
}

// IsOwnedName reports whether a cluster or user entry name is dkctl-owned.
func IsOwnedName(name string) bool { return strings.HasPrefix(name, Prefix) }

// isOwnedContext reports whether ctx is dkctl-owned (its user is dkctl-*).
func isOwnedContext(ctx *clientcmdapi.Context) bool {
	return ctx != nil && IsOwnedName(ctx.AuthInfo)
}

// IsDkctlContext reports whether cfg's context name is dkctl-owned.
func IsDkctlContext(cfg *clientcmdapi.Config, name string) bool {
	if cfg == nil {
		return false
	}
	return isOwnedContext(cfg.Contexts[name])
}

// IsDkctlRWContext reports whether cfg's context name is a dkctl rw context
// (its user is dkctl-*-rw).
func IsDkctlRWContext(cfg *clientcmdapi.Config, name string) bool {
	if !IsDkctlContext(cfg, name) {
		return false
	}
	return strings.HasSuffix(cfg.Contexts[name].AuthInfo, "-"+string(catalog.RW))
}

// execArgs are the `dkctl eks token` arguments of a user, exactly as spec
// 6.1.3 fixes them. Nothing else is added: older dkctl binaries reject
// unknown flags, and `eks token` finds the dkctl cluster name for its
// login hints from the synced catalog instead.
func execArgs(c catalog.Cluster, profile string) []string {
	return []string{"eks", "token",
		"--cluster-name", c.EKSName,
		"--region", c.Region,
		"--profile", profile}
}

// Generate builds the dkctl kubeconfig (spec 6.1.3).
func Generate(in Input) (*Result, error) {
	if !filepath.IsAbs(in.Executable) {
		return nil, fmt.Errorf("dkctl 실행 파일 경로가 절대경로가 아닙니다: %q", in.Executable)
	}
	if !filepath.IsAbs(in.Home) {
		return nil, fmt.Errorf("dkctl 홈 경로가 절대경로가 아닙니다: %q", in.Home)
	}
	cfg := clientcmdapi.NewConfig()
	if len(strings.TrimSpace(string(in.Existing))) > 0 {
		old, err := clientcmd.Load(in.Existing)
		if err != nil {
			return nil, &ParseError{Path: home.Paths{Root: in.Home}.Kubeconfig(), Err: err}
		}
		cfg = old
	}
	res := &Result{}

	// Remember namespaces and users of existing dkctl contexts, then drop
	// every dkctl-owned entry; user entries stay untouched.
	oldNS := map[string]string{}
	oldUser := map[string]string{}
	for name, ctx := range cfg.Contexts {
		if isOwnedContext(ctx) {
			oldNS[name] = ctx.Namespace
			oldUser[name] = ctx.AuthInfo
			delete(cfg.Contexts, name)
		}
	}
	for name := range cfg.Clusters {
		if IsOwnedName(name) {
			delete(cfg.Clusters, name)
		}
	}
	for name := range cfg.AuthInfos {
		if IsOwnedName(name) {
			delete(cfg.AuthInfos, name)
		}
	}

	var clusters []catalog.Cluster
	if in.Catalog != nil {
		clusters = in.Catalog.Clusters
	}
	for _, c := range clusters {
		rp, ok := in.Profiles[c.Name]
		if !ok || rp.RO == "" {
			return nil, fmt.Errorf("클러스터 %s의 AWS 프로필이 해석되지 않았습니다", c.Name)
		}
		ca, err := c.CADataPEM()
		if err != nil {
			return nil, fmt.Errorf("클러스터 %s의 certificateAuthorityData: %w", c.Name, err)
		}
		kc := clientcmdapi.NewCluster()
		kc.Server = c.Endpoint
		kc.CertificateAuthorityData = ca
		cfg.Clusters[ClusterName(c.Name)] = kc

		modes := []struct {
			m       catalog.Mode
			profile string
		}{{catalog.RO, rp.RO}}
		if c.HasRW() {
			if rp.RW == "" {
				return nil, fmt.Errorf("클러스터 %s의 rw AWS 프로필이 해석되지 않았습니다", c.Name)
			}
			modes = append(modes, struct {
				m       catalog.Mode
				profile string
			}{catalog.RW, rp.RW})
		}
		for _, md := range modes {
			user := clientcmdapi.NewAuthInfo()
			user.Exec = &clientcmdapi.ExecConfig{
				APIVersion:         ExecAPIVersion,
				Command:            in.Executable,
				Args:               execArgs(c, md.profile),
				Env:                []clientcmdapi.ExecEnvVar{{Name: home.EnvHome, Value: in.Home}},
				InstallHint:        InstallHint,
				ProvideClusterInfo: false,
				InteractiveMode:    clientcmdapi.IfAvailableExecInteractiveMode,
			}
			cfg.AuthInfos[UserName(c.Name, md.m)] = user

			ctxName := ContextName(c.Name, md.m)
			if _, clash := cfg.Contexts[ctxName]; clash {
				res.Warnings = append(res.Warnings, fmt.Sprintf(
					"경고: dkctl kubeconfig에 직접 추가한 컨텍스트의 이름이 dkctl 컨텍스트 이름과 겹쳐 dkctl 항목으로 대체합니다: %q", ctxName))
			}
			ctx := clientcmdapi.NewContext()
			ctx.Cluster = ClusterName(c.Name)
			ctx.AuthInfo = UserName(c.Name, md.m)
			if ns, ok := oldNS[ctxName]; ok {
				ctx.Namespace = ns
			} else {
				ctx.Namespace = c.Namespace()
			}
			cfg.Contexts[ctxName] = ctx
		}
	}

	// Contexts the user created with a dkctl user under another name than
	// <cluster>-ro/-rw are dkctl-owned (6.1.3) and are not recreated: say
	// so instead of dropping them silently.
	// The wording depends on whether the user's cluster is still in the
	// standard: only then is anything recreated for it.
	inCatalog := map[string]catalog.Cluster{}
	for _, c := range clusters {
		inCatalog[c.Name] = c
	}
	deleted := map[string]bool{}
	for _, name := range sortedKeys(oldUser) {
		user := oldUser[name]
		if _, kept := cfg.Contexts[name]; kept || name == strings.TrimPrefix(user, Prefix) {
			continue
		}
		deleted[name] = true
		base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(user, Prefix), "-"+string(catalog.RO)), "-"+string(catalog.RW))
		c, ok := inCatalog[base]
		if !ok {
			res.Warnings = append(res.Warnings, fmt.Sprintf(
				"경고: 표준에서 빠진 클러스터의 dkctl 사용자를 쓰던 컨텍스트를 삭제했습니다: %q(클러스터 %s, 사용자 %s).",
				name, base, user))
			continue
		}
		recreated := ContextName(c.Name, catalog.RO)
		if c.HasRW() {
			recreated += ", " + ContextName(c.Name, catalog.RW)
		}
		res.Warnings = append(res.Warnings, fmt.Sprintf(
			"경고: dkctl 사용자를 쓰는 컨텍스트를 삭제했습니다: %q(사용자 %s). 이 클러스터에 대해 dkctl이 다시 만드는 컨텍스트는 다음뿐입니다: %s. namespace만 바꾸려면 'kubectl config set-context --current --namespace=…'를 쓰세요.",
			name, user, recreated))
	}

	// current-context: keep it when it names a context of the dkctl
	// kubeconfig or of the user files (rw included), or when the user files
	// could not all be read; otherwise reset it to the first cluster's ro
	// context.
	cur := cfg.CurrentContext
	_, inDkctl := cfg.Contexts[cur]
	_, wasDkctl := oldNS[cur] // a dkctl context this run removed
	if cur == "" || (!inDkctl && (wasDkctl || (!in.UserContexts[cur] && !in.UserContextsUnknown))) {
		next := ""
		if len(clusters) > 0 {
			next = ContextName(clusters[0].Name, catalog.RO)
		}
		// No Korean particle follows a context name: its form would
		// depend on the name's last syllable.
		why := "이전 컨텍스트를 kubeconfig에서 찾을 수 없습니다."
		if deleted[cur] {
			why = "이전 컨텍스트가 삭제되었습니다."
		}
		if next != cur {
			if cur == "" {
				res.Notices = append(res.Notices, fmt.Sprintf("현재 컨텍스트를 설정했습니다: %s", next))
			} else if next == "" {
				res.Notices = append(res.Notices, fmt.Sprintf("현재 컨텍스트를 비웠습니다: %q. %s", cur, why))
			} else {
				res.Notices = append(res.Notices, fmt.Sprintf("현재 컨텍스트를 바꿨습니다: %q -> %s. %s", cur, next, why))
			}
		}
		cfg.CurrentContext = next
	}

	data, err := clientcmd.Write(*cfg)
	if err != nil {
		return nil, err
	}
	res.Data = data
	res.Config = cfg
	return res, nil
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ParseError reports a dkctl kubeconfig that cannot be parsed. Its message
// includes the recovery hint (RecoveryHint): apply cannot regenerate the
// file without dropping the user's own entries in it.
type ParseError struct {
	Path string
	Err  error
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("기존 dkctl kubeconfig를 해석할 수 없습니다: %v. %s", e.Err, RecoveryHint(e.Path))
}

func (e *ParseError) Unwrap() error { return e.Err }

// RecoveryHint tells how to recover from an unparseable dkctl kubeconfig.
// It says in words what to do instead of giving a shell command, so it
// holds for any shell (cmd.exe and PowerShell included) and for paths with
// spaces; the paths are quoted.
func RecoveryHint(path string) string {
	return fmt.Sprintf("이 파일을 다른 이름으로 옮긴 뒤 'dkctl config apply'를 실행해 다시 만드세요(직접 추가했던 항목은 옮겨 둔 파일에서 복사하세요). 옮길 파일: %s, 새 이름: %s",
		quotePath(path), quotePath(path+".broken"))
}

// quotePath quotes a path for a message. Windows paths cannot contain '"',
// so they are quoted as is (%q would double every backslash).
func quotePath(p string) string {
	if runtime.GOOS == "windows" {
		return `"` + p + `"`
	}
	return strconv.Quote(p)
}

// ExecCommand returns the exec command of the first (by name) dkctl-owned
// user in cfg, or "".
func ExecCommand(cfg *clientcmdapi.Config) string {
	if cfg == nil {
		return ""
	}
	names := make([]string, 0, len(cfg.AuthInfos))
	for n := range cfg.AuthInfos {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if a := cfg.AuthInfos[n]; IsOwnedName(n) && a != nil && a.Exec != nil {
			return a.Exec.Command
		}
	}
	return ""
}

// ReadExecCommand loads the dkctl kubeconfig at path and returns its exec
// command (see ExecCommand). A missing file yields "".
func ReadExecCommand(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	cfg, err := clientcmd.Load(data)
	if err != nil {
		return "", err
	}
	return ExecCommand(cfg), nil
}

// CommandPathMismatch reports whether the exec command recorded in the dkctl
// kubeconfig differs from exe (both compared after Clean). An empty
// recorded command (no dkctl users yet) is not a mismatch.
func CommandPathMismatch(kubeconfigPath, exe string) (recorded string, mismatch bool) {
	recorded, err := ReadExecCommand(kubeconfigPath)
	if err != nil || recorded == "" {
		return recorded, false
	}
	return recorded, filepath.Clean(recorded) != filepath.Clean(exe)
}

// CommandPathWarning is the stderr line for a command path mismatch.
func CommandPathWarning(recorded, exe string) string {
	return fmt.Sprintf("경고: dkctl kubeconfig에 기록된 실행 파일 경로가 지금 실행한 dkctl과 다릅니다(기록: %s, 현재: %s). 'dkctl config apply'를 실행하세요.", recorded, exe)
}

// LockTimeout bounds how long Write waits for the kubeconfig lock.
var LockTimeout = 10 * time.Second

// lockName is client-go's kubeconfig lock file name convention.
func lockName(path string) string { return path + ".lock" }

// lock follows client-go clientcmd's convention (tools/clientcmd/loader.go
// lockFile): create "<file>.lock" with O_CREATE|O_EXCL and remove it when
// done, so dkctl does not race `kubectl config` writes. Unlike client-go it
// waits (polling) up to LockTimeout instead of failing at once.
func lock(path string) (func(), error) {
	if err := fsutil.EnsureDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	name := lockName(path)
	deadline := time.Now().Add(LockTimeout)
	for {
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(name) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("kubeconfig 잠금 파일을 얻지 못했습니다: %s (다른 kubectl/dkctl이 쓰는 중이거나 남은 잠금 파일입니다. 남은 파일이면 삭제하세요)", name)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Write writes data to path under the client-go kubeconfig lock, atomically
// and with 0600 permissions. It replaces the file without looking at it;
// a read-modify-write must use Update so a concurrent `kubectl config`
// change is not lost.
func Write(path string, data []byte) error {
	unlock, err := lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	return fsutil.WriteFileAtomic(path, data, home.FilePerm)
}

// Update is a read-modify-write of the kubeconfig at path under the
// client-go "<file>.lock" lock, which is held from the read to the atomic
// write (client-go ModifyConfig re-reads its destination under the same
// lock). fn receives the current content (nil when the file does not
// exist) and returns the new content; when fn returns an error nothing is
// written and that error is returned. Every dkctl change derived from the
// existing file (Apply, `dkctl use`/current-context switches) should go
// through Update rather than a separate read and Write.
func Update(path string, fn func(existing []byte) ([]byte, error)) error {
	unlock, err := lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	existing, err := os.ReadFile(path) //nolint:gosec // G304: the dkctl kubeconfig path
	if errors.Is(err, os.ErrNotExist) {
		existing, err = nil, nil
	}
	if err != nil {
		return err
	}
	data, err := fn(existing)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, data, home.FilePerm)
}

// Remove deletes the kubeconfig at path under the client-go lock. A
// missing file is not an error.
func Remove(path string) error {
	unlock, err := lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// LoadMerged loads and merges the kubeconfig files in precedence order
// (first file wins, missing files are skipped), like kubectl does for a
// KUBECONFIG list. It only reads the given files.
func LoadMerged(files []string) (*clientcmdapi.Config, error) {
	var prec []string
	for _, f := range files {
		if f != "" {
			prec = append(prec, f)
		}
	}
	rules := &clientcmd.ClientConfigLoadingRules{Precedence: prec}
	return rules.Load()
}

// ContextNames returns the context names defined in files. When some
// files cannot be loaded, the names from the files that could are still
// returned (never nil) together with the error, so callers can tell that
// the set may be incomplete.
func ContextNames(files []string) (map[string]bool, error) {
	cfg, err := LoadMerged(files)
	out := map[string]bool{}
	if cfg != nil {
		for n := range cfg.Contexts {
			out[n] = true
		}
	}
	return out, err
}

// Active describes the context a command will use.
type Active struct {
	Context string
	User    string
	// RW is true for a dkctl rw context.
	RW bool
	// Dkctl is true for a dkctl-owned context.
	Dkctl bool
}

// ActiveContext resolves the context in effect for the merged KUBECONFIG
// list files: override (a --context value) if non-empty, else the merged
// current-context.
func ActiveContext(files []string, override string) (Active, error) {
	cfg, err := LoadMerged(files)
	if err != nil {
		return Active{}, err
	}
	name := override
	if name == "" {
		name = cfg.CurrentContext
	}
	a := Active{Context: name}
	if ctx := cfg.Contexts[name]; ctx != nil {
		a.User = ctx.AuthInfo
		a.Dkctl = IsDkctlContext(cfg, name)
		a.RW = IsDkctlRWContext(cfg, name)
	}
	return a, nil
}
