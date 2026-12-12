// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ideyedi/dkctl/internal/buildinfo"
	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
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
	fullSHARe  = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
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
	case shortSHARe.MatchString(ref):
		return 0, &Error{Code: ExitGeneric, Msg: "전체 커밋 SHA(40자리 또는 64자리)를 지정하세요."}
	}
	return RefName, nil
}

// CheckRepo validates a repo argument.
func CheckRepo(repo string) error {
	if repo == "" {
		return &Error{Code: ExitNoRepo, Msg: "표준 설정 저장소가 지정되지 않았습니다. --repo를 지정하세요."}
	}
	if strings.HasPrefix(repo, "-") {
		return &Error{Code: ExitGeneric, Msg: fmt.Sprintf("repo는 '-'로 시작할 수 없습니다: %q", RedactURL(repo))}
	}
	return nil
}

// ResolveSource returns the repo and ref a sync would use (6.2.2 step 2):
// flag, then config.yaml standard.*, then the build defaults. --unpin
// selects the build defaults and cannot be combined with --repo/--ref.
func ResolveSource(uc *userconfig.UserConfig, repoFlag, refFlag string, unpin bool) (repo, ref string, err error) {
	if unpin {
		if repoFlag != "" || refFlag != "" {
			return "", "", &Error{Code: ExitGeneric, Msg: "--unpin은 --repo, --ref와 함께 쓸 수 없습니다."}
		}
		return buildinfo.ConfigRepoURL, buildinfo.DefaultConfigRef, nil
	}
	repo, ref = repoFlag, refFlag
	if repo == "" && uc != nil {
		repo = uc.Standard.Repo
	}
	if repo == "" {
		repo = buildinfo.ConfigRepoURL
	}
	if ref == "" && uc != nil {
		ref = uc.Standard.Ref
	}
	if ref == "" {
		ref = buildinfo.DefaultConfigRef
	}
	return repo, ref, nil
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
	l, err := Lock(p, wait)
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
	repo, ref, err := ResolveSource(uc, opts.Repo, opts.Ref, opts.Unpin)
	if err != nil {
		return nil, err
	}

	// 3. argument checks
	if err := CheckRepo(repo); err != nil {
		return nil, err
	}
	kind := RefName
	if ref != "" {
		if kind, err = CheckRef(ref); err != nil {
			return nil, err
		}
	}
	gitBin, err := lookGit()
	if err != nil {
		return nil, newError(ExitGeneric, err, "git을 찾을 수 없습니다. git을 설치한 뒤 다시 실행하세요(https://git-scm.com/downloads).")
	}
	fetchRepo := normalizeRepo(repo)
	res := &SyncResult{Repo: RedactURL(repo), Ref: ref, PrevCommit: *prev, DryRun: opts.DryRun}

	// 4. staging
	staging, err := os.MkdirTemp(p.StandardDir(), stagingPrefix)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)
	if err := fetchInto(ctx, gitBin, fetchRepo, ref, kind, staging, stderr); err != nil {
		return nil, err
	}

	// 5. signature, 6. commit + manifest
	commit, err := runGit(ctx, gitBin, gitCall{Dir: staging, Args: []string{"rev-parse", "--verify", "HEAD"}})
	if err != nil {
		return nil, newError(ExitGeneric, err, "커밋을 확인할 수 없습니다: %v", err)
	}
	if kind == RefSHA && !strings.EqualFold(commit, ref) {
		return nil, newError(ExitRefMissing, nil, "ref '%s'를 찾을 수 없습니다.", ref)
	}
	res.Commit = commit
	if err := verifySignature(ctx, gitBin, staging, commit, stderr); err != nil {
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
	if err := os.RemoveAll(filepath.Join(staging, ".git")); err != nil {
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
	res.Security = dangerousChanges(old, cur)
	printSecurityBlock(stderr, res.Security)

	// 9. dry-run
	if opts.DryRun {
		summarize(old, cur).print(opts.Stdout)
		return res, nil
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
	rollback := func(cause error) error {
		msg := fmt.Sprintf("표준 설정 적용 실패: %v", cause)
		if err := os.RemoveAll(current); err != nil {
			return newError(ExitGeneric, cause, "%s\n새 설정 제거 실패: %v. 'dkctl config apply'를 다시 실행하세요.", msg, err)
		}
		if !hadOld {
			if err := restoreFirstSync(p, prevKube, kubeErr, k9sExisted); err != nil {
				return newError(ExitGeneric, cause, "%s\n이전 kubeconfig/k9s 설정 복원 실패: %v", msg, err)
			}
			return newError(ExitGeneric, cause, "%s", msg)
		}
		if err := fsutil.Rename(backup, current); err != nil {
			return newError(ExitGeneric, cause, "%s\n이전 설정 복원 실패: %v. 'dkctl config apply'를 다시 실행하세요.", msg, err)
		}
		var oldFiles map[string]string
		if prevState != nil {
			oldFiles = prevState.Files
		} else if m, err := buildManifest(current); err == nil {
			oldFiles = m
		}
		if _, err := applyFunc(p, ApplyOptions{Locked: true, Stderr: stderr, manifest: oldFiles, skipState: true, quietExtraHosts: true}); err != nil {
			return newError(ExitGeneric, cause, "%s\n이전 설정 재적용도 실패했습니다: %v. 'dkctl config apply'를 다시 실행하세요.", msg, err)
		}
		return newError(ExitGeneric, cause, "%s", msg)
	}
	if _, err := applyFunc(p, ApplyOptions{Locked: true, Stderr: stderr, manifest: files, skipState: true, quietExtraHosts: true}); err != nil {
		return nil, rollback(err)
	}

	// 11. state, config.yaml, cleanup
	now := nowFunc().UTC()
	st := &State{
		Repo:          repo,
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
	if opts.Repo != "" || opts.Ref != "" || opts.Unpin {
		if opts.Unpin {
			uc.Standard.Repo, uc.Standard.Ref = "", ""
		} else {
			uc.Standard.Repo, uc.Standard.Ref = fetchRepo, ref
		}
		if err := userconfig.SaveTo(p, uc); err != nil {
			fmt.Fprintf(stderr, "경고: config.yaml에 repo/ref를 저장하지 못했습니다: %v\n", err)
		}
	}
	if hadOld {
		if err := os.RemoveAll(backup); err != nil {
			fmt.Fprintf(stderr, "경고: 이전 표준 설정을 지우지 못했습니다(%s): %v\n", backup, err)
		}
	}
	*prev = commit

	// 12. result
	shownRef := ref
	if shownRef == "" {
		shownRef = "HEAD"
	}
	fmt.Fprintf(opts.Stdout, "표준 설정 동기화 완료: %s @ %s (클러스터 %d개)\n", shownRef, short(commit), res.Clusters)
	return res, nil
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

// normalizeRepo makes an existing local path absolute (git runs some
// commands inside the staging directory). URLs and scp-like addresses are
// returned unchanged.
func normalizeRepo(repo string) string {
	if strings.Contains(repo, "://") {
		return repo
	}
	if _, err := os.Stat(repo); err != nil { //nolint:gosec // G703: the user names the repository path
		return repo
	}
	if abs, err := filepath.Abs(repo); err == nil {
		return abs
	}
	return repo
}

// fetchInto checks out ref of repo into the empty directory staging.
func fetchInto(ctx context.Context, gitBin, repo, ref string, kind RefKind, staging string, stderr io.Writer) error {
	fail := func(err error) error { return gitFailure(err, repo, ref, stderr) }
	if kind != RefSHA {
		args := []string{"clone", "--depth", "1"}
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
	_, ferr := runGit(ctx, gitBin, gitCall{Dir: staging, Args: []string{"fetch", "--depth", "1"}, Pos: []string{"origin", ref}, Timeout: gitNetworkTimeout})
	if ferr == nil {
		if _, err := runGit(ctx, gitBin, gitCall{Dir: staging, Args: []string{"checkout", "--quiet", "--detach"}, Pos: []string{"FETCH_HEAD"}, EndOfOptions: true}); err != nil {
			return fail(err)
		}
		return nil
	}
	// The server may refuse fetching a commit by SHA: retry with a full
	// clone, unless the failure is clearly network or authentication.
	var ge *gitError
	if errors.As(ferr, &ge) {
		if k := classifyGit(ge.Stderr, ge.TimedOut); k == failNetwork || k == failAuth {
			return fail(ferr)
		}
	}
	if err := emptyDir(staging); err != nil {
		return err
	}
	if _, err := runGit(ctx, gitBin, gitCall{Args: []string{"clone", "--no-checkout"}, Pos: []string{repo, staging}, Timeout: gitNetworkTimeout}); err != nil {
		return fail(err)
	}
	// A commit missing from the full clone (or a SHA of the other object
	// format) is "ref 없음"; checkout's wording for it varies by git version.
	if _, err := runGit(ctx, gitBin, gitCall{Dir: staging, Args: []string{"rev-parse", "--verify", "--quiet"}, Pos: []string{ref + "^{commit}"}, EndOfOptions: true}); err != nil {
		return newError(ExitRefMissing, err, "ref '%s'를 찾을 수 없습니다.", ref)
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

// gitFailure prints git's (redacted) stderr and maps the failure to the
// 6.2.2 table.
func gitFailure(err error, repo, ref string, stderr io.Writer) error {
	var ge *gitError
	if !errors.As(err, &ge) {
		return newError(ExitGeneric, err, "git 실행 실패: %v", err)
	}
	if msg := strings.TrimSpace(RedactGitStderr(ge.Stderr)); msg != "" {
		fmt.Fprintln(stderr, msg)
	}
	switch classifyGit(ge.Stderr, ge.TimedOut) {
	case failNetwork:
		return newError(ExitNetwork, err, "표준 설정 저장소에 연결할 수 없습니다(%s). 네트워크/VPN을 확인하세요.", RedactURL(repo))
	case failAuth:
		return newError(ExitAuth, err, "표준 설정 저장소 인증에 실패했습니다. git 자격증명을 확인하세요.")
	case failRef:
		return newError(ExitRefMissing, err, "ref '%s'를 찾을 수 없습니다.", ref)
	}
	return newError(ExitGeneric, err, "표준 설정 저장소를 받지 못했습니다(%s): %s", RedactURL(repo), oneLine(RedactGitStderr(ge.Stderr)))
}

// verifySignature checks the SSH signature of HEAD (6.2.2 step 5).
func verifySignature(ctx context.Context, gitBin, dir, commit string, stderr io.Writer) error {
	signers, enabled := allowedSigners()
	if !enabled {
		fmt.Fprintln(stderr, "경고: 이 빌드에는 서명 검증 키(allowed_signers)가 없어 표준 설정 커밋 서명을 확인하지 않습니다.")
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
	tmp, err := os.MkdirTemp("", "dkctl-verify-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	name := filepath.Join(tmp, "allowed_signers")
	if err := os.WriteFile(name, signers, 0o600); err != nil {
		return err
	}
	noProgram := filepath.Join(tmp, "no-such-program")
	_, err = runGit(ctx, gitBin, gitCall{
		Dir: dir,
		Config: []string{
			"gpg.format=ssh",
			"gpg.ssh.allowedSignersFile=" + name,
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
			if msg := strings.TrimSpace(RedactGitStderr(ge.Stderr)); msg != "" {
				fmt.Fprintln(stderr, msg)
			}
		}
		return newError(ExitSignature, err, "표준 설정 서명 검증 실패: 커밋 %s", commit)
	}
	return nil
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
