// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ideyedi/dkctl/internal/buildinfo"
	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/logx"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

// SyncOptions are the `dkctl config sync` flags.
type SyncOptions struct {
	Repo   string // --repo
	Ref    string // --ref
	Unpin  bool   // --unpin
	DryRun bool   // --dry-run
	Stdout io.Writer
	Stderr io.Writer
	// LockWait is how long to wait for standard/.lock: 0 means
	// DefaultLockWait, a negative value means try once.
	LockWait time.Duration
}

// SyncResult describes a sync (also returned for --dry-run).
type SyncResult struct {
	Repo       string // redacted
	Ref        string
	Commit     string
	PrevCommit string
	Clusters   int
	DryRun     bool
	// Security are the [보안 확인 필요] items.
	Security []string
	// Warnings are validation warnings.
	Warnings []string
}

var (
	fullSHARe = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	// upperSHARe is a full SHA written with some upper-case letters: git
	// would look it up as a branch or tag name.
	upperSHARe = regexp.MustCompile(`^(?:[0-9A-Fa-f]{40}|[0-9A-Fa-f]{64})$`)
	shortSHARe = regexp.MustCompile(`^[0-9a-f]{7,39}$`)
)

// RefKind classifies a ref argument (6.2.2 step 3).
type RefKind int

// Ref kinds.
const (
	RefName RefKind = iota // branch or tag
	RefSHA                 // full 40/64 hex commit
)

// CheckRef validates a ref argument.
func CheckRef(ref string) (RefKind, error) {
	switch {
	case strings.HasPrefix(ref, "-"):
		return 0, &Error{Code: ExitGeneric, Msg: fmt.Sprintf("ref는 '-'로 시작할 수 없습니다: %q", ref)}
	case fullSHARe.MatchString(ref):
		return RefSHA, nil
	case upperSHARe.MatchString(ref):
		return 0, &Error{Code: ExitGeneric, Msg: fmt.Sprintf("커밋 SHA는 소문자로 지정하세요: %s", strings.ToLower(ref))}
	case shortSHARe.MatchString(ref):
		return 0, &Error{Code: ExitGeneric, Msg: "전체 커밋 SHA(40자리 또는 64자리)를 지정하세요."}
	}
	return RefName, nil
}

// supportedRepoForms lists the repository address forms sync accepts
// (GIT_ALLOW_PROTOCOL=https:ssh:file, 6.2.2 step 4).
const supportedRepoForms = "https://, ssh://, file://, scp 형식(user@host:path), 로컬 경로"

// CheckRepo validates a repo argument. URLs must use a scheme git is
// allowed to use (https, ssh, file); scp-like addresses and local paths
// are accepted as they are.
func CheckRepo(repo string) error {
	if repo == "" {
		return &Error{Code: ExitNoRepo, Msg: "표준 설정 저장소가 지정되지 않았습니다. --repo를 지정하세요."}
	}
	if strings.HasPrefix(repo, "-") {
		return &Error{Code: ExitGeneric, Msg: fmt.Sprintf("repo는 '-'로 시작할 수 없습니다: %q", RedactURL(repo))}
	}
	if scheme, _, ok := strings.Cut(repo, "://"); ok {
		switch strings.ToLower(scheme) {
		case "https", "ssh", "file", "git+ssh", "ssh+git":
		default:
			return &Error{Code: ExitGeneric, Msg: fmt.Sprintf("지원하지 않는 저장소 주소입니다: %q. 지원하는 형식: %s", RedactURL(repo), supportedRepoForms)}
		}
	}
	return nil
}

// SourceOrigin says where the repo or ref of a sync came from (6.2.2
// step 2).
type SourceOrigin string

// Source origins.
const (
	OriginFlag    SourceOrigin = "flag"        // --repo / --ref
	OriginConfig  SourceOrigin = "config.yaml" // standard.repo / standard.ref
	OriginDefault SourceOrigin = "default"     // build default
)

// Source is the repo and ref a sync uses and where each came from.
type Source struct {
	Repo, Ref         string
	RepoFrom, RefFrom SourceOrigin
}

// ResolveSourceInfo returns the repo and ref a sync would use (6.2.2 step
// 2) with their origin: flag, then config.yaml standard.*, then the build
// defaults. --unpin selects the build defaults and cannot be combined with
// --repo/--ref.
func ResolveSourceInfo(uc *userconfig.UserConfig, repoFlag, refFlag string, unpin bool) (Source, error) {
	if unpin {
		if repoFlag != "" || refFlag != "" {
			return Source{}, &Error{Code: ExitGeneric, Msg: "--unpin은 --repo, --ref와 함께 쓸 수 없습니다."}
		}
		return Source{Repo: buildinfo.ConfigRepoURL, Ref: buildinfo.DefaultConfigRef, RepoFrom: OriginDefault, RefFrom: OriginDefault}, nil
	}
	s := Source{Repo: repoFlag, Ref: refFlag, RepoFrom: OriginFlag, RefFrom: OriginFlag}
	if s.Repo == "" && uc != nil && uc.Standard.Repo != "" {
		s.Repo, s.RepoFrom = uc.Standard.Repo, OriginConfig
	}
	if s.Repo == "" {
		s.Repo, s.RepoFrom = buildinfo.ConfigRepoURL, OriginDefault
	}
	if s.Ref == "" && uc != nil && uc.Standard.Ref != "" {
		s.Ref, s.RefFrom = uc.Standard.Ref, OriginConfig
	}
	if s.Ref == "" {
		s.Ref, s.RefFrom = buildinfo.DefaultConfigRef, OriginDefault
	}
	return s, nil
}

// ResolveSource returns the repo and ref a sync would use (see
// ResolveSourceInfo).
func ResolveSource(uc *userconfig.UserConfig, repoFlag, refFlag string, unpin bool) (repo, ref string, err error) {
	s, err := ResolveSourceInfo(uc, repoFlag, refFlag, unpin)
	return s.Repo, s.Ref, err
}

// refHint is appended to ref errors when the ref is the one pinned in
// config.yaml (the user did not type it).
func (s Source) refHint() string {
	if s.RefFrom != OriginConfig {
		return ""
	}
	return " config.yaml에 고정된 ref입니다. --ref로 다른 ref를 지정하거나 'dkctl config sync --unpin'으로 고정을 해제하세요."
}

// repoHint is refHint for repository errors.
func (s Source) repoHint() string {
	if s.RepoFrom != OriginConfig {
		return ""
	}
	return " config.yaml에 고정된 repo입니다. --repo로 다른 저장소를 지정하거나 'dkctl config sync --unpin'으로 고정을 해제하세요."
}

// withHint appends hint to the message of a *Error.
func withHint(err error, hint string) error {
	var e *Error
	if hint == "" || !errors.As(err, &e) {
		return err
	}
	return &Error{Code: e.Code, Msg: e.Error() + hint, Err: e.Err}
}

func refMissing(err error, ref string, src Source) error {
	return newError(ExitRefMissing, err, "ref '%s'를 찾을 수 없습니다.%s", ref, src.refHint())
}

// Sync implements `dkctl config sync` (6.2.2).
func Sync(ctx context.Context, p home.Paths, opts SyncOptions) (*SyncResult, error) {
	if opts.Stdout == nil {
		opts.Stdout = io.Discard
	}
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	prev := ""
	if st, err := LoadState(p); err == nil {
		prev = st.Commit
	}
	res, err := doSync(ctx, p, opts, &prev)
	if err != nil {
		return res, withKeptSuffix(err, prev)
	}
	return res, nil
}

func withKeptSuffix(err error, prev string) error {
	suffix := keptSuffix(prev)
	var e *Error
	if errors.As(err, &e) {
		return &Error{Code: e.ExitCode(), Msg: e.Error() + "\n" + suffix, Err: e.Err}
	}
	return &Error{Code: ExitGeneric, Msg: err.Error() + "\n" + suffix, Err: err}
}

func doSync(ctx context.Context, p home.Paths, opts SyncOptions, prev *string) (*SyncResult, error) {
	stderr := opts.Stderr
	if err := fsutil.EnsureDir(p.StandardDir()); err != nil {
		return nil, err
	}

	// 1. lock + recovery
	wait := opts.LockWait
	if wait == 0 {
		wait = DefaultLockWait
	} else if wait < 0 {
		wait = 0
	}
	l, err := lockNotify(ctx, p, wait, stderr)
	if err != nil {
		return nil, lockError(err, true)
	}
	defer l.Unlock()
	if err := recoverLocked(p, stderr); err != nil {
		fmt.Fprintf(stderr, "경고: 표준 설정 복구 중 오류: %v\n", err)
	}
	var prevState *State
	if st, err := LoadState(p); err == nil {
		prevState = st
		*prev = st.Commit
	} else {
		*prev = ""
	}

	// 2. repo/ref
	uc, err := userconfig.LoadFrom(p)
	if err != nil {
		return nil, err
	}
	src, err := ResolveSourceInfo(uc, opts.Repo, opts.Ref, opts.Unpin)
	if err != nil {
		return nil, err
	}
	repo, ref := src.Repo, src.Ref
	logx.Info("standard source", "repo", RedactURL(repo), "repoFrom", string(src.RepoFrom), "ref", ref, "refFrom", string(src.RefFrom))

	// 3. argument checks
	if err := CheckRepo(repo); err != nil {
		return nil, withHint(err, src.repoHint())
	}
	kind := RefName
	if ref != "" {
		if kind, err = CheckRef(ref); err != nil {
			return nil, withHint(err, src.refHint())
		}
	}
	gitBin, err := lookGit()
	if err != nil {
		return nil, newError(ExitGeneric, err, "git을 찾을 수 없습니다. git을 설치한 뒤 다시 실행하세요(https://git-scm.com/downloads).")
	}
	fetchRepo, local, err := resolveRepo(repo)
	if err != nil {
		return nil, withHint(err, src.repoHint())
	}
	target := fetchTarget{Repo: fetchRepo, Local: local, Ref: ref, Src: src}
	res := &SyncResult{Repo: RedactURL(fetchRepo), Ref: ref, PrevCommit: *prev, DryRun: opts.DryRun}

	// 4. staging
	staging, err := os.MkdirTemp(p.StandardDir(), stagingPrefix)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)
	logx.Debug("standard staging", "dir", staging)
	fmt.Fprintf(stderr, "표준 설정 저장소 받는 중: %s (%s)…\n", RedactURL(fetchRepo), shownRef(ref))
	if err := fetchInto(ctx, gitBin, target, kind, staging, stderr); err != nil {
		return nil, err
	}

	// 5. signature, 6. commit + manifest
	commit, err := runGit(ctx, gitBin, gitCall{Dir: staging, Args: []string{"rev-parse", "--verify", "HEAD"}})
	if err != nil {
		return nil, newError(ExitGeneric, err, "커밋을 확인할 수 없습니다: %v", err)
	}
	if kind == RefSHA && !strings.EqualFold(commit, ref) {
		if isTagObject(ctx, gitBin, staging, ref) {
			return nil, newError(ExitRefMissing, nil, "ref '%s'를 찾을 수 없습니다. 이 SHA는 커밋이 아니라 태그 객체입니다. 태그 이름이나 커밋 SHA(git rev-parse <태그>^{commit})를 지정하세요.", ref)
		}
		return nil, refMissing(nil, ref, src)
	}
	res.Commit = commit
	logx.Info("standard commit fetched", "commit", commit)
	if err := verifySignature(ctx, gitBin, staging, commit, p.StandardDir(), stderr); err != nil {
		return nil, err
	}
	files, err := walkManifest(staging, true)
	if err != nil {
		var ue *UnsafePathError
		if errors.As(err, &ue) {
			return nil, newError(ExitValidation, err, "표준 설정 검증 실패: %s", strings.Join(ue.Problems, "; "))
		}
		return nil, err
	}
	if err := checkCaseCollisions(ctx, gitBin, staging); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(filepath.Join(staging, ".git")); err != nil {
		return nil, err
	}
	// git creates files with the umask; dkctl home files are 0600/0700
	// (5.5.1). Modes are not part of the manifest.
	if err := restrictPerms(staging); err != nil {
		return nil, err
	}

	// 7. validation
	v := validateTree(staging, files, buildinfo.Version)
	for _, w := range v.Warnings {
		if !strings.HasPrefix(w, "경고") {
			w = "경고: " + w
		}
		fmt.Fprintln(stderr, w)
	}
	res.Warnings = v.Warnings
	if len(v.Problems) > 0 {
		return nil, &Error{Code: ExitValidation, Msg: "표준 설정 검증 실패: " + strings.Join(v.Problems, "; ")}
	}
	if catalog.ExtraEndpointHostsSet() {
		fmt.Fprintln(stderr, catalog.ExtraEndpointHostsWarning())
	}
	res.Clusters = len(v.Catalog.Clusters)

	// 8. dangerous changes
	old := loadTree(p.StandardCurrent(), *prev)
	cur := &tree{Dir: staging, Files: files, Catalog: v.Catalog, Commit: commit}
	if w := emptyCatalogWarning(old, cur); w != "" {
		fmt.Fprintln(stderr, w)
		res.Warnings = append(res.Warnings, w)
	}
	res.Security = dangerousChanges(old, cur)
	printSecurityBlock(stderr, res.Security)
	sum := summarize(old, cur)

	// 9. dry-run
	if opts.DryRun {
		sum.setSource(prevState, uc, opts, fetchRepo, ref)
		sum.print(opts.Stdout)
		return res, nil
	}

	// An interrupt that arrived after the fetch stops here, before
	// anything outside standard/ changes.
	if ctx.Err() != nil {
		return nil, interruptedError(ctx.Err())
	}

	// 10. swap + apply
	stdDir := p.StandardDir()
	backup := filepath.Join(stdDir, fmt.Sprintf("%s%d", oldPrefix, nowFunc().Unix()))
	if _, err := os.Lstat(backup); err == nil {
		backup = filepath.Join(stdDir, fmt.Sprintf("%s%d", oldPrefix, nowFunc().UnixNano()))
	}
	current := p.StandardCurrent()
	// Without a previous standard there is nothing to re-apply on failure:
	// remember the kubeconfig and whether the k9s directory existed so a
	// failed first sync can put them back.
	prevKube, kubeErr := os.ReadFile(p.Kubeconfig())
	_, k9sErr := os.Lstat(p.K9sDir())
	k9sExisted := !errors.Is(k9sErr, os.ErrNotExist)
	hadOld, err := fsutil.SwapDir(current, staging, backup)
	if err != nil {
		return nil, newError(ExitGeneric, err, "표준 설정 교체 실패: %v", err)
	}
	const fixAndApply = "위 오류를 해결한 뒤 'dkctl config apply'를 실행하세요."
	rollback := func(cause error) error {
		msg := fmt.Sprintf("표준 설정 적용 실패: %v", cause)
		if err := os.RemoveAll(current); err != nil {
			return newError(ExitGeneric, cause, "%s\n새 설정 제거 실패: %v. %s", msg, err, fixAndApply)
		}
		if !hadOld {
			if err := restoreFirstSync(p, prevKube, kubeErr, k9sExisted); err != nil {
				return newError(ExitGeneric, cause, "%s\n이전 kubeconfig/k9s 설정 복원 실패: %v", msg, err)
			}
			return newError(ExitGeneric, cause, "%s", msg)
		}
		if err := fsutil.Rename(backup, current); err != nil {
			return newError(ExitGeneric, cause, "%s\n이전 설정 복원 실패: %v. %s", msg, err, fixAndApply)
		}
		// An unparseable dkctl kubeconfig stops apply before it writes
		// anything, and would stop the re-apply the same way: the files
		// are as before, and the error already tells how to recover.
		var pe *kubeconfig.ParseError
		if errors.As(cause, &pe) {
			return newError(ExitGeneric, cause, "%s", msg)
		}
		var oldFiles map[string]string
		if prevState != nil {
			oldFiles = prevState.Files
		} else if m, err := buildManifest(current); err == nil {
			oldFiles = m
		}
		if _, err := applyFunc(p, ApplyOptions{Locked: true, Stderr: stderr, manifest: oldFiles, skipState: true, quietExtraHosts: true}); err != nil {
			if err.Error() == cause.Error() {
				return newError(ExitGeneric, cause, "%s\n이전 설정 재적용도 같은 오류로 실패했습니다. %s", msg, fixAndApply)
			}
			return newError(ExitGeneric, cause, "%s\n이전 설정 재적용도 실패했습니다: %v. %s", msg, err, fixAndApply)
		}
		return newError(ExitGeneric, cause, "%s", msg)
	}
	// Notices such as "현재 컨텍스트를 설정했습니다: …" are printed only once
	// the sync succeeded: a rollback undoes them.
	var notices []string
	if _, err := applyFunc(p, ApplyOptions{Locked: true, Stderr: stderr, manifest: files, skipState: true, quietExtraHosts: true, notices: &notices}); err != nil {
		return nil, rollback(err)
	}

	// 11. state, config.yaml, cleanup
	now := nowFunc().UTC()
	st := &State{
		Repo:          fetchRepo,
		Ref:           ref,
		Commit:        commit,
		SyncedAt:      now,
		AppliedAt:     now,
		SchemaVersion: v.Standard.SchemaVersion,
		DkctlVersion:  buildinfo.Version,
		Files:         files,
	}
	if err := writeState(p, st); err != nil {
		return nil, rollback(fmt.Errorf("상태 파일 쓰기 실패: %w", err))
	}
	// The apply above rendered ~/.dkctl/k9s just before syncedAt.
	markRendered(p.K9sDir(), now)
	if opts.Repo != "" || opts.Ref != "" || opts.Unpin {
		pinRepo, pinRef := fetchRepo, ref
		if opts.Unpin {
			pinRepo, pinRef = "", ""
		}
		if err := userconfig.SetStandardSource(p.UserConfig(), pinRepo, pinRef); err != nil {
			fmt.Fprintf(stderr, "경고: config.yaml에 repo/ref를 저장하지 못했습니다: %v\n", err)
		}
	}
	if hadOld {
		if err := os.RemoveAll(backup); err != nil {
			fmt.Fprintf(stderr, "경고: 이전 표준 설정을 지우지 못했습니다(%s): %v\n", backup, err)
		}
	}
	*prev = commit
	for _, n := range notices {
		fmt.Fprintln(stderr, n)
	}

	// 12. result
	if line := sum.clusterLine(); line != "" && old != nil {
		fmt.Fprintln(opts.Stdout, line)
	}
	fmt.Fprintf(opts.Stdout, "표준 설정 동기화 완료: %s @ %s (클러스터 %d개)\n", shownRef(ref), short(commit), res.Clusters)
	return res, nil
}

// shownRef is ref for messages ("HEAD" when empty).
func shownRef(ref string) string {
	if ref == "" {
		return "HEAD"
	}
	return ref
}

// emptyCatalogWarning warns when the new catalog drops every cluster of
// the previous one: applying it removes all dkctl contexts.
func emptyCatalogWarning(old, cur *tree) string {
	if old == nil || old.Catalog == nil || cur == nil || cur.Catalog == nil {
		return ""
	}
	if n := len(old.Catalog.Clusters); n > 0 && len(cur.Catalog.Clusters) == 0 {
		return fmt.Sprintf("경고: 새 표준 설정에 클러스터가 하나도 없습니다(이전 %d개). 적용하면 dkctl 컨텍스트가 모두 지워집니다.", n)
	}
	return ""
}

// isTagObject reports whether sha names an annotated tag object in the
// repository at dir.
func isTagObject(ctx context.Context, gitBin, dir, sha string) bool {
	t, err := runGit(ctx, gitBin, gitCall{Dir: dir, Args: []string{"cat-file", "-t"}, Pos: []string{sha}, EndOfOptions: true})
	return err == nil && t == "tag"
}

// checkCaseCollisions fails validation when two paths of HEAD differ only
// in letter case: a case-insensitive file system (macOS, Windows) keeps
// one of them, so users on different OSes would get different files.
func checkCaseCollisions(ctx context.Context, gitBin, dir string) error {
	out, err := runGit(ctx, gitBin, gitCall{Dir: dir, Args: []string{"ls-tree", "-r", "-z", "--name-only", "HEAD"}})
	if err != nil {
		return newError(ExitGeneric, err, "커밋의 파일 목록을 읽을 수 없습니다: %v", err)
	}
	if c := caseCollisions(strings.Split(out, "\x00")); len(c) > 0 {
		return newError(ExitValidation, nil, "표준 설정 검증 실패: 대소문자만 다른 경로가 있습니다(macOS/Windows에서는 하나만 남습니다): %s", strings.Join(c, "; "))
	}
	return nil
}

// caseCollisions returns "a, b" for every pair of paths (files or their
// parent directories) that are equal ignoring case.
func caseCollisions(files []string) []string {
	all := map[string]bool{}
	for _, f := range files {
		if f == "" {
			continue
		}
		parts := strings.Split(f, "/")
		for i := range parts {
			all[strings.Join(parts[:i+1], "/")] = true
		}
	}
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	sort.Strings(names)
	seen := map[string]string{}
	var out []string
	for _, n := range names {
		k := strings.ToLower(n)
		if prev, ok := seen[k]; ok {
			out = append(out, prev+", "+n)
			continue
		}
		seen[k] = n
	}
	return out
}

// restrictPerms sets the dkctl home permissions (directories 0700, files
// 0600) on the tree at root. Changes go through an os.Root so that nothing
// outside root is touched; symlinks are left for validation to refuse.
func restrictPerms(root string) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	return fs.WalkDir(r.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return r.Chmod(path, home.DirPerm) //nolint:gosec // G302: 0700 is the dkctl home directory mode
		case d.Type().IsRegular():
			return r.Chmod(path, home.FilePerm)
		}
		return nil
	})
}

// restoreFirstSync undoes what a failed apply of a first sync (no previous
// standard) wrote: the dkctl kubeconfig gets its previous content back (or
// is removed when there was none) and a k9s directory that did not exist
// before is removed. kubeErr is the error of reading the kubeconfig before
// the apply: a file that could not be read for another reason than not
// existing is left as is.
func restoreFirstSync(p home.Paths, prevKube []byte, kubeErr error, k9sExisted bool) error {
	var errs []error
	switch {
	case kubeErr == nil:
		if err := kubeconfig.Write(p.Kubeconfig(), prevKube); err != nil {
			errs = append(errs, err)
		}
	case errors.Is(kubeErr, os.ErrNotExist):
		if err := kubeconfig.Remove(p.Kubeconfig()); err != nil {
			errs = append(errs, err)
		}
	}
	if !k9sExisted {
		if err := os.RemoveAll(p.K9sDir()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// resolveRepo prepares repo for git. A local path ("~" and "~/" expand to
// the user home) must exist and is made absolute (git runs some commands
// inside the staging directory); local reports that case. URLs and
// scp-like addresses are returned unchanged.
func resolveRepo(repo string) (resolved string, local bool, err error) {
	if strings.Contains(repo, "://") || scpLike(repo) {
		return repo, false, nil
	}
	path := expandTilde(repo)
	if _, err := os.Stat(path); err != nil { //nolint:gosec // G703: the user names the repository path
		if errors.Is(err, os.ErrNotExist) {
			return "", true, newError(ExitGeneric, err, "로컬 저장소 경로를 찾을 수 없습니다: %s", path)
		}
		return "", true, newError(ExitGeneric, err, "로컬 저장소 경로를 확인할 수 없습니다: %v", err)
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if !isGitRepoDir(path) {
		return "", true, newError(ExitGeneric, nil, "git 저장소가 아닙니다: %s. 저장소를 git clone으로 복사한 사본을 지정하세요(zip으로 받은 파일에는 커밋과 서명 정보가 없어 쓸 수 없습니다).", path)
	}
	return path, true, nil
}

// isGitRepoDir reports whether a local repository path is something git
// clone accepts: a work tree (.git directory or file), a bare repository
// (HEAD, objects/ and refs/, git's own test), or a file (a git bundle;
// git reports its problems itself).
func isGitRepoDir(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || !fi.IsDir() {
		return true
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(path + ".git")); err == nil {
		return true // git clone also tries <path>.git
	}
	head, herr := os.Stat(filepath.Join(path, "HEAD"))
	objects, oerr := os.Stat(filepath.Join(path, "objects"))
	refs, rerr := os.Stat(filepath.Join(path, "refs"))
	return herr == nil && oerr == nil && rerr == nil && head.Mode().IsRegular() && objects.IsDir() && refs.IsDir()
}

// expandTilde replaces a leading "~" or "~/" with the user home.
func expandTilde(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") && (runtime.GOOS != "windows" || !strings.HasPrefix(path, `~\`)) {
		return path
	}
	h := home.UserHome()
	if h == "" {
		return path
	}
	return filepath.Join(h, path[1:])
}

// scpLike reports whether repo is an scp-like git address
// ([user@]host:path): a colon before any slash, as git decides it. A
// Windows drive letter (C:\x, C:/x) is a local path.
func scpLike(repo string) bool {
	colon := strings.Index(repo, ":")
	if colon <= 0 {
		return false
	}
	if slash := strings.IndexAny(repo, `/\`); slash >= 0 && slash < colon {
		return false
	}
	if colon == 1 && runtime.GOOS == "windows" {
		return false
	}
	return true
}

// fetchTarget is what fetchInto checks out.
type fetchTarget struct {
	// Repo is the address passed to git (an absolute path when Local).
	Repo string
	// Local is true for a local path (not a URL or scp-like address).
	Local bool
	Ref   string
	// Src is where repo and ref came from (for error hints).
	Src Source
}

// fetchInto checks out t.Ref of t.Repo into the empty directory staging.
func fetchInto(ctx context.Context, gitBin string, t fetchTarget, kind RefKind, staging string, stderr io.Writer) error {
	repo, ref := t.Repo, t.Ref
	fail := func(err error) error { return gitFailure(err, t, stderr) }
	if kind != RefSHA {
		args := []string{"clone", "--quiet"}
		if !t.Local {
			// git ignores --depth for a local path, with a warning that
			// suggests file:// instead.
			args = append(args, "--depth", "1")
		}
		if ref != "" {
			args = append(args, "--branch", ref)
		}
		args = append(args, "--single-branch")
		if _, err := runGit(ctx, gitBin, gitCall{Args: args, Pos: []string{repo, staging}, Timeout: gitNetworkTimeout}); err != nil {
			return fail(err)
		}
		return nil
	}

	initArgs := []string{"init", "--quiet"}
	if len(ref) == 64 {
		initArgs = append(initArgs, "--object-format=sha256")
	}
	if _, err := runGit(ctx, gitBin, gitCall{Dir: staging, Args: initArgs}); err != nil {
		return fail(err)
	}
	if _, err := runGit(ctx, gitBin, gitCall{Dir: staging, Args: []string{"remote", "add"}, Pos: []string{"origin", repo}}); err != nil {
		return fail(err)
	}
	_, ferr := runGit(ctx, gitBin, gitCall{Dir: staging, Args: []string{"fetch", "--quiet", "--depth", "1"}, Pos: []string{"origin", ref}, Timeout: gitNetworkTimeout})
	if ferr == nil {
		if _, err := runGit(ctx, gitBin, gitCall{Dir: staging, Args: []string{"checkout", "--quiet", "--detach"}, Pos: []string{"FETCH_HEAD"}, EndOfOptions: true}); err != nil {
			return fail(err)
		}
		return nil
	}
	// The server may refuse fetching a commit by SHA: retry with a full
	// clone, unless the failure is clearly network or authentication (or
	// the user interrupted).
	var ge *gitError
	if errors.As(ferr, &ge) {
		if k := classifyGit(ge.Stderr, ge.TimedOut); ge.Canceled || k == failNetwork || k == failAuth || k == failTLS {
			return fail(ferr)
		}
	}
	if err := emptyDir(staging); err != nil {
		return err
	}
	if _, err := runGit(ctx, gitBin, gitCall{Args: []string{"clone", "--quiet", "--no-checkout"}, Pos: []string{repo, staging}, Timeout: gitNetworkTimeout}); err != nil {
		return fail(err)
	}
	// A commit missing from the full clone (or a SHA of the other object
	// format) is "ref 없음"; checkout's wording for it varies by git version.
	if _, err := runGit(ctx, gitBin, gitCall{Dir: staging, Args: []string{"rev-parse", "--verify", "--quiet"}, Pos: []string{ref + "^{commit}"}, EndOfOptions: true}); err != nil {
		if ge := (*gitError)(nil); errors.As(err, &ge) && ge.Canceled {
			return interruptedError(err)
		}
		return refMissing(err, ref, t.Src)
	}
	if _, err := runGit(ctx, gitBin, gitCall{Dir: staging, Args: []string{"checkout", "--quiet", "--detach"}, Pos: []string{ref}, EndOfOptions: true}); err != nil {
		return fail(err)
	}
	return nil
}

func emptyDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// gitFailure maps a failed fetch to the 6.2.2 table. git's (redacted)
// stderr is shown once: printed before the error for the classified
// failures, embedded in the error (its last fatal line) otherwise.
func gitFailure(err error, t fetchTarget, stderr io.Writer) error {
	var ge *gitError
	if !errors.As(err, &ge) {
		return newError(ExitGeneric, err, "git 실행 실패: %v", err)
	}
	if ge.Canceled {
		return interruptedError(err)
	}
	repo := RedactURL(t.Repo)
	msg := strings.TrimSpace(RedactGitStderr(ge.Stderr))
	kind := classifyGit(ge.Stderr, ge.TimedOut)
	if kind != failOther && msg != "" {
		fmt.Fprintln(stderr, msg)
	}
	hint := t.Src.repoHint()
	switch kind {
	case failNetwork:
		return newError(ExitNetwork, err, "표준 설정 저장소에 연결할 수 없습니다(%s). 네트워크/VPN을 확인하세요.%s", repo, hint)
	case failAuth:
		return newError(ExitAuth, err, "표준 설정 저장소 인증에 실패했습니다. git 자격증명을 확인하세요.%s", hint)
	case failRef:
		return refMissing(err, t.Ref, t.Src)
	case failTLS:
		return newError(ExitGeneric, err, "표준 설정 저장소(%s)의 서버 인증서를 확인할 수 없습니다. 사내 프록시나 자체 CA를 쓴다면 git의 http.sslCAInfo를 설정하세요.%s", repo, hint)
	case failServer:
		return newError(ExitGeneric, err, "표준 설정 저장소 서버 오류입니다(%s). 잠시 후 다시 실행하세요.%s", repo, hint)
	}
	reason := gitReasons(msg)
	if reason == "" {
		reason = fmt.Sprint(ge.Err) // e.g. "exit status 127" from a broken git
		if ge.TimedOut {
			reason += " (시간 초과)"
		}
	}
	return newError(ExitGeneric, err, "표준 설정 저장소를 받지 못했습니다(%s): %s%s", repo, reason, hint)
}

// maxGitReasons bounds the git lines gitReasons keeps.
const maxGitReasons = 3

// gitReasons returns the distinct "fatal:"/"error:" lines of the
// (redacted) git stderr in order, at most maxGitReasons of them, joined
// with "; ". git often ends with a generic line ("Could not read from
// remote repository.") after the specific cause, so the last line alone
// is not enough. Without such lines it returns the last non-empty line.
func gitReasons(stderr string) string {
	var out []string
	seen := map[string]bool{}
	last := ""
	for _, l := range strings.Split(stderr, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		last = l
		if !strings.HasPrefix(l, "fatal:") && !strings.HasPrefix(l, "error:") {
			continue
		}
		if seen[l] {
			continue
		}
		seen[l] = true
		if len(out) < maxGitReasons {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		return last
	}
	return strings.Join(out, "; ")
}

// sshFingerprintRe matches an SSH key fingerprint in git's verify output.
var sshFingerprintRe = regexp.MustCompile(`SHA256:[A-Za-z0-9+/=]+`)

// verifySignature checks the SSH signature of HEAD (6.2.2 step 5). The
// temporary allowed_signers file is written under tmpParent (standard/,
// outside the staging tree so the manifest is not affected).
func verifySignature(ctx context.Context, gitBin, dir, commit, tmpParent string, stderr io.Writer) error {
	signers, enabled := allowedSigners()
	if !enabled {
		fmt.Fprintln(stderr, "경고: 이 빌드에는 서명 검증 키(allowed_signers)가 없어 표준 설정 커밋 서명을 확인하지 않습니다.")
		logx.Info("standard signature not verified: no allowed_signers in this build")
		return nil
	}
	if err := checkSigningGit(ctx, gitBin); err != nil {
		return err
	}
	// git verify-commit picks the verifier from the signature itself, not
	// from gpg.format: an OpenPGP or X.509 signature would be checked
	// against the user's gpg/gpgsm keyring instead of allowed_signers.
	// Require an SSH signature, and make the other verifiers fail anyway.
	raw, err := runGit(ctx, gitBin, gitCall{Dir: dir, Args: []string{"cat-file", "commit", "HEAD"}})
	if err != nil {
		return newError(ExitSignature, err, "표준 설정 서명 검증 실패: 커밋 %s", commit)
	}
	if kind := commitSignatureKind(raw); kind != sigSSH {
		fmt.Fprintln(stderr, kind.message())
		return newError(ExitSignature, nil, "표준 설정 서명 검증 실패: 커밋 %s", commit)
	}
	tmp, err := os.MkdirTemp(tmpParent, verifyPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	name := filepath.Join(tmp, "allowed_signers")
	if err := os.WriteFile(name, signers, home.FilePerm); err != nil {
		return err
	}
	// No revocation list: an empty file keeps one from the user's git
	// config out and git quiet about a missing one.
	revoked := filepath.Join(tmp, "revoked_keys")
	if err := os.WriteFile(revoked, nil, home.FilePerm); err != nil {
		return err
	}
	keygen, err := lookSSHKeygen(gitBin)
	if err != nil {
		return newError(ExitGeneric, err, "표준 설정 서명 검증에 필요한 ssh-keygen(OpenSSH)을 찾을 수 없습니다. OpenSSH 클라이언트를 설치하세요.")
	}
	// Every setting that decides the verdict is pinned with -c, which
	// beats the user's git config files and GIT_CONFIG_* variables: the
	// verifier program (gpg.ssh.program would otherwise run whatever the
	// user's config names, e.g. a signing-only helper or a fake), the
	// signers, the revocation list and the trust level.
	noProgram := filepath.Join(tmp, "no-such-program")
	_, err = runGit(ctx, gitBin, gitCall{
		Dir: dir,
		Config: []string{
			"gpg.format=ssh",
			"gpg.ssh.program=" + keygen,
			"gpg.ssh.allowedSignersFile=" + name,
			"gpg.ssh.revocationFile=" + revoked,
			"gpg.minTrustLevel=fully",
			"gpg.program=" + noProgram,
			"gpg.openpgp.program=" + noProgram,
			"gpg.x509.program=" + noProgram,
		},
		Args: []string{"verify-commit"},
		Pos:  []string{"HEAD"},
	})
	if err != nil {
		var ge *gitError
		if errors.As(err, &ge) {
			if ge.Canceled {
				return interruptedError(err)
			}
			printVerifyFailure(stderr, RedactGitStderr(ge.Stderr))
		}
		logx.Info("standard signature verification failed", "commit", commit)
		return newError(ExitSignature, err, "표준 설정 서명 검증 실패: 커밋 %s", commit)
	}
	logx.Info("standard signature verified", "commit", commit)
	return nil
}

// lookSSHKeygen returns the absolute path of the ssh-keygen that verifies
// signatures. Replaced in tests.
var lookSSHKeygen = func(gitBin string) (string, error) {
	return findSSHKeygen(runtime.GOOS, gitBin, exec.LookPath, isRegularFile)
}

// findSSHKeygen picks ssh-keygen for goos. On Windows it is the copy Git
// for Windows ships next to git (<Git>/usr/bin): git puts that directory
// first in the PATH of its children, so it is the ssh-keygen git ran
// before gpg.ssh.program was pinned. The Windows OpenSSH client on PATH
// (System32\OpenSSH) can be too old for `ssh-keygen -Y find-principals`
// and is only the fallback. Elsewhere PATH comes first and the copy next
// to git is the fallback.
func findSSHKeygen(goos, gitBin string, lookPath func(string) (string, error), isFile func(string) bool) (string, error) {
	bundled := func() string {
		if gitBin == "" {
			return ""
		}
		exe := "ssh-keygen"
		if goos == "windows" {
			exe += ".exe"
		}
		gitDir := filepath.Dir(gitBin)
		// <Git>/cmd/git.exe, <Git>/bin/git.exe and <Git>/mingw64/bin/git.exe.
		for _, c := range []string{
			filepath.Join(gitDir, "..", "usr", "bin", exe),
			filepath.Join(gitDir, "..", "..", "usr", "bin", exe),
		} {
			if isFile(c) {
				return c
			}
		}
		return ""
	}
	if goos == "windows" {
		if c := bundled(); c != "" {
			return filepath.Abs(c)
		}
	}
	p, err := lookPath("ssh-keygen")
	if err == nil {
		return filepath.Abs(p)
	}
	if c := bundled(); c != "" {
		return filepath.Abs(c)
	}
	return "", err
}

// isRegularFile reports whether path is (or links to) a regular file.
func isRegularFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// printVerifyFailure explains a failed verify-commit. git prints "Good
// ... signature" even when the key is not in allowed_signers ("No
// principal matched"); that line reads like success, so it is replaced.
// Other output is shown as git's.
func printVerifyFailure(stderr io.Writer, out string) {
	out = strings.TrimSpace(out)
	if strings.Contains(strings.ToLower(out), "no principal matched") {
		fp := sshFingerprintRe.FindString(out)
		if fp == "" {
			fp = "알 수 없음"
		}
		fmt.Fprintf(stderr, "서명 키(%s)가 이 dkctl 빌드의 허용 목록(allowed_signers)에 없습니다.\n", fp)
		return
	}
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			fmt.Fprintln(stderr, "git: "+l)
		}
	}
}

// sigKind is the kind of signature found on a commit object.
type sigKind int

const (
	sigNone  sigKind = iota // no signature header
	sigSSH                  // every signature header is an SSH signature
	sigOther                // an OpenPGP, X.509 or unknown signature
)

func (k sigKind) message() string {
	if k == sigNone {
		return "커밋에 서명이 없습니다."
	}
	return "커밋 서명이 SSH 서명이 아닙니다(OpenPGP/X.509 서명은 허용하지 않습니다)."
}

// sshSignatureArmor starts an SSH signature (ssh-keygen -Y sign).
const sshSignatureArmor = "-----BEGIN SSH SIGNATURE-----"

// commitSignatureKind inspects the headers of a raw commit object (`git
// cat-file commit` output): every gpgsig/gpgsig-sha256 header must hold an
// SSH signature.
func commitSignatureKind(raw string) sigKind {
	header, _, _ := strings.Cut(strings.ReplaceAll(raw, "\r\n", "\n"), "\n\n")
	kind := sigNone
	for _, line := range strings.Split(header, "\n") {
		if strings.HasPrefix(line, " ") {
			continue // continuation of a multi-line header
		}
		name, value, _ := strings.Cut(line, " ")
		if name != "gpgsig" && name != "gpgsig-sha256" {
			continue
		}
		if strings.TrimSpace(value) != sshSignatureArmor {
			return sigOther
		}
		kind = sigSSH
	}
	return kind
}

// checkSigningGit fails when git is older than 2.34 (SSH signatures).
func checkSigningGit(ctx context.Context, gitBin string) error {
	out, err := runGit(ctx, gitBin, gitCall{Args: []string{"version"}})
	if err != nil {
		return newError(ExitGeneric, err, "git 버전을 확인할 수 없습니다: %v", err)
	}
	v, ok := parseGitVersion(out)
	if !ok {
		return newError(ExitGeneric, nil, "git 버전을 해석할 수 없습니다: %q", out)
	}
	if versionLess(v, minSigningGit) {
		return newError(ExitGeneric, nil, "표준 설정 서명 검증에는 git 2.34 이상이 필요합니다(현재 %d.%d.%d).", v[0], v[1], v[2])
	}
	return nil
}

// GitVersionOK reports whether git exists and, when signature verification
// is enabled in this build, is new enough (for doctor).
func GitVersionOK(ctx context.Context) (version string, verificationEnabled bool, err error) {
	_, enabled := allowedSigners()
	gitBin, err := lookGit()
	if err != nil {
		return "", enabled, err
	}
	out, err := runGit(ctx, gitBin, gitCall{Args: []string{"version"}})
	if err != nil {
		return "", enabled, err
	}
	if enabled {
		err = checkSigningGit(ctx, gitBin)
	}
	return out, enabled, err
}
