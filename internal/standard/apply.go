// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/k9scfg"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/logx"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

// K9sRenderInput is what the k9s renderer needs (6.2.3 step 2). It mirrors
// k9scfg.RenderOptions.
type K9sRenderInput struct {
	// StandardK9sDir is current/k9s.
	StandardK9sDir string
	// OverridesDir is ~/.dkctl/overrides/k9s.
	OverridesDir string
	// K9sDir is the target K9S_CONFIG_DIR.
	K9sDir   string
	Catalog  *catalog.ClusterCatalog
	Standard *catalog.Standard
	GOOS     string
}

// K9sRenderOutput mirrors k9scfg.RenderResult.
type K9sRenderOutput struct {
	Written  []string
	Removed  []string
	Warnings []string
}

// RenderK9s renders the dedicated k9s directory. It calls k9scfg.Render;
// tests may replace it to inject failures.
var RenderK9s = func(in K9sRenderInput) (*K9sRenderOutput, error) {
	r, err := k9scfg.Render(k9scfg.RenderOptions{
		StandardK9sDir: in.StandardK9sDir,
		OverridesDir:   in.OverridesDir,
		K9sDir:         in.K9sDir,
		Catalog:        in.Catalog,
		Standard:       in.Standard,
		GOOS:           in.GOOS,
	})
	if err != nil {
		return nil, err
	}
	if r == nil {
		return &K9sRenderOutput{}, nil
	}
	return &K9sRenderOutput{Written: r.Written, Removed: r.Removed, Warnings: r.Warnings}, nil
}

// ApplyOptions configures Apply.
type ApplyOptions struct {
	// Locked is true when the caller already holds standard/.lock (sync,
	// tui auto-apply, use). Standalone apply takes the lock itself.
	Locked bool
	// K9sDir overrides the target k9s directory (dkctl tui
	// --dkctl-k9s-dir). Empty means ~/.dkctl/k9s.
	K9sDir string
	// Stderr receives warnings and notices (nil = discard).
	Stderr io.Writer

	// Set by Sync: the in-memory manifest to check current/ against,
	// whether to leave state.json alone and whether the
	// DKCTL_EXTRA_ENDPOINT_HOSTS warning was already printed.
	manifest        map[string]string
	skipState       bool
	quietExtraHosts bool
	// notices, when set, collects the kubeconfig notices (current-context
	// changes) instead of printing them: sync prints them only once it
	// succeeded.
	notices *[]string
}

// ApplyResult describes a successful apply.
type ApplyResult struct {
	Kubeconfig string
	K9sDir     string
	Clusters   int
	K9s        *K9sRenderOutput
	// Warnings are every warning and notice written to Stderr.
	Warnings []string
}

// applyFunc is the apply used by Sync (replaced in tests, 6.2.6).
var applyFunc = Apply

// Apply implements `dkctl config apply` (6.2.3): integrity check of
// current/, kubeconfig regeneration and k9s rendering. It never uses the
// network. Files already written are not rolled back on failure; running
// it again converges.
func Apply(p home.Paths, opts ApplyOptions) (*ApplyResult, error) {
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	if !opts.Locked {
		l, err := LockNotify(p, DefaultLockWait, stderr)
		if err != nil {
			return nil, lockError(err, false)
		}
		defer l.Unlock()
	}

	var st *State
	want := opts.manifest
	if want == nil {
		var err error
		st, err = LoadState(p)
		if err != nil {
			return nil, err
		}
		want = st.Files
	}
	current := p.StandardCurrent()
	if _, err := os.Stat(current); errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotSynced
	}

	// 0. integrity and path safety
	got, err := buildManifest(current)
	if err != nil {
		var ue *UnsafePathError
		if errors.As(err, &ue) {
			return nil, newError(ExitGeneric, err, "표준 설정 경로 안전성 검사 실패: %s", strings.Join(ue.Problems, "; "))
		}
		return nil, err
	}
	if changed := diffManifests(want, got); len(changed) > 0 {
		return nil, newError(ExitGeneric, nil, "표준 설정 파일이 동기화 이후 로컬에서 변경되었습니다: %s. 'dkctl config sync'로 다시 받으세요.", strings.Join(changed, ", "))
	}
	loaded, err := loadDir(current, st)
	if err != nil {
		return nil, err
	}
	if err := loaded.Catalog.Validate(); err != nil {
		return nil, newError(ExitGeneric, err, "표준 설정 검증 실패: %v", err)
	}

	res := &ApplyResult{Kubeconfig: p.Kubeconfig(), K9sDir: opts.K9sDir, Clusters: len(loaded.Catalog.Clusters)}
	if res.K9sDir == "" {
		res.K9sDir = p.K9sDir()
	}
	warn := func(msg string) {
		res.Warnings = append(res.Warnings, msg)
		fmt.Fprintln(stderr, msg)
	}
	if !opts.quietExtraHosts && catalog.ExtraEndpointHostsSet() {
		warn(catalog.ExtraEndpointHostsWarning())
	}

	// 1. kubeconfig
	uc, err := userconfig.LoadFrom(p)
	if err != nil {
		return nil, err
	}
	profiles, pw, err := uc.Resolve(loaded.Catalog)
	if err != nil {
		return nil, err
	}
	for _, w := range pw {
		warn(w)
	}
	for _, w := range uc.UnknownProfileClusters(loaded.Catalog) {
		warn("경고: " + w)
	}
	exe, err := kubeconfig.ExecutableFunc()
	if err != nil {
		return nil, fmt.Errorf("dkctl 실행 파일 경로를 알 수 없습니다: %w", err)
	}
	// Names that could be read are kept; when some file is unreadable the
	// current-context is left alone (it may name one of its contexts).
	userCtx, ctxErr := kubeconfig.ContextNames(UserKubeconfigFiles(p))
	if ctxErr != nil {
		warn(fmt.Sprintf("사용자 kubeconfig를 읽을 수 없어 사용자 컨텍스트를 확인하지 못했습니다: %v", ctxErr))
	}
	// Read, merge and write under the kubeconfig lock so a concurrent
	// `kubectl config` change is not overwritten.
	var gen *kubeconfig.Result
	var genErr error
	err = kubeconfig.Update(p.Kubeconfig(), func(existing []byte) ([]byte, error) {
		gen, genErr = kubeconfig.Generate(kubeconfig.Input{
			Catalog:             loaded.Catalog,
			Profiles:            profiles,
			Executable:          exe,
			Home:                p.Root,
			Existing:            existing,
			UserContexts:        userCtx,
			UserContextsUnknown: ctxErr != nil,
		})
		if genErr != nil {
			return nil, genErr
		}
		return gen.Data, nil
	})
	if genErr != nil {
		return nil, genErr
	}
	if err != nil {
		return nil, fmt.Errorf("kubeconfig 쓰기 실패: %w", err)
	}
	for _, w := range gen.Warnings {
		warn(w)
	}
	for _, n := range gen.Notices {
		if opts.notices != nil {
			res.Warnings = append(res.Warnings, n)
			*opts.notices = append(*opts.notices, n)
			continue
		}
		warn(n)
	}
	logx.Debug("kubeconfig written", "path", p.Kubeconfig(), "clusters", len(loaded.Catalog.Clusters))

	// 2. k9s
	out, err := RenderK9s(K9sRenderInput{
		StandardK9sDir: loaded.K9sDir(),
		OverridesDir:   p.OverridesK9sDir(),
		K9sDir:         res.K9sDir,
		Catalog:        loaded.Catalog,
		Standard:       loaded.Standard,
		GOOS:           runtime.GOOS,
	})
	if err != nil {
		return nil, fmt.Errorf("k9s 설정 생성 실패: %w", err)
	}
	if out == nil {
		out = &K9sRenderOutput{}
	}
	res.K9s = out
	logx.Debug("k9s config rendered", "dir", res.K9sDir, "written", out.Written, "removed", out.Removed)
	for _, w := range out.Warnings {
		warn(w)
	}

	// 3. appliedAt, and the rendering time of this k9s directory alone
	// (K9sStaleNotices).
	now := nowFunc().UTC()
	markRendered(res.K9sDir, now)
	if !opts.skipState && st != nil {
		st.AppliedAt = now
		if err := writeState(p, st); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// UserKubeconfigFiles returns the user's kubeconfig files: the KUBECONFIG
// entries other than the dkctl kubeconfig, or ~/.kube/config when
// KUBECONFIG is unset. Missing files are kept (loaders skip them).
func UserKubeconfigFiles(p home.Paths) []string {
	own := cleanAbs(p.Kubeconfig())
	var out []string
	if env := os.Getenv("KUBECONFIG"); env != "" {
		for _, f := range filepath.SplitList(env) {
			if f == "" || samePath(cleanAbs(f), own) {
				continue
			}
			out = append(out, f)
		}
		return out
	}
	if h := home.UserHome(); h != "" {
		def := filepath.Join(h, ".kube", "config")
		if _, err := os.Stat(def); err == nil {
			out = append(out, def)
		}
	}
	return out
}

func cleanAbs(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return filepath.Clean(a)
	}
	return filepath.Clean(p)
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
