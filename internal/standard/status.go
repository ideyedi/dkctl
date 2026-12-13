// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

// RemoteState is the --check-remote outcome (6.2.4).
type RemoteState string

// Remote states.
const (
	RemoteNotChecked RemoteState = ""
	RemoteLatest     RemoteState = "latest"  // 최신
	RemoteBehind     RemoteState = "behind"  // 뒤처짐
	RemoteUnknown    RemoteState = "unknown" // 원격 확인 불가
)

// Status is the data of `dkctl config status` (6.2.4).
type Status struct {
	Synced    bool
	Repo      string // redacted
	Ref       string
	Commit    string
	SyncedAt  time.Time
	AppliedAt time.Time
	// AgeDays is the number of whole days since SyncedAt.
	AgeDays  int
	Clusters int
	// CurrentErr is set when the installed standard (current/) cannot be
	// read; Clusters is then unknown (0).
	CurrentErr   error
	ManagedFiles int
	// OverridesUsed is true when overrides/k9s holds at least one file.
	OverridesUsed bool
	// Pinned is true when config.yaml sets standard.repo or standard.ref.
	Pinned     bool
	PinnedRepo string // redacted
	PinnedRef  string
	Remote     RemoteState
	// RemoteCommit is the remote commit of Ref (when checked).
	RemoteCommit string
	// RemoteReason says why the remote could not be checked
	// (RemoteUnknown).
	RemoteReason string
}

// StatusInfo collects the status. With checkRemote it runs
// `git ls-remote -- <repo> <ref>` (15s); failures yield RemoteUnknown and
// no error.
func StatusInfo(ctx context.Context, p home.Paths, checkRemote bool) (*Status, error) {
	s := &Status{}
	uc, err := userconfig.LoadFrom(p)
	if err != nil {
		return nil, err
	}
	if uc.Standard.Repo != "" || uc.Standard.Ref != "" {
		s.Pinned = true
		s.PinnedRepo = RedactURL(uc.Standard.Repo)
		s.PinnedRef = uc.Standard.Ref
	}
	s.OverridesUsed = hasAnyFile(p.OverridesK9sDir())
	s.ManagedFiles = countManaged(p.K9sManaged())

	st, err := LoadState(p)
	if errors.Is(err, ErrNotSynced) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	s.Synced = true
	s.Repo = RedactURL(st.Repo)
	s.Ref = st.Ref
	s.Commit = st.Commit
	s.SyncedAt = st.SyncedAt
	s.AppliedAt = st.AppliedAt
	if !st.SyncedAt.IsZero() {
		s.AgeDays = int(nowFunc().Sub(st.SyncedAt).Hours() / 24)
	}
	l, err := loadDir(p.StandardCurrent(), st)
	switch {
	case errors.Is(err, ErrNotSynced):
		s.CurrentErr = fmt.Errorf("%s 디렉터리가 없습니다", p.StandardCurrent())
	case err != nil:
		s.CurrentErr = err
	default:
		s.Clusters = len(l.Catalog.Clusters)
	}

	if checkRemote {
		repo, ref, _ := ResolveSource(uc, "", "", false)
		s.Remote, s.RemoteCommit, s.RemoteReason = remoteState(ctx, repo, ref, st.Commit)
	}
	return s, nil
}

// remoteState compares commit with the remote commit of ref. For
// RemoteUnknown the third value is the reason.
func remoteState(ctx context.Context, repo, ref, commit string) (RemoteState, string, string) {
	if kind, err := CheckRef(ref); err != nil {
		return RemoteUnknown, "", err.Error()
	} else if kind == RefSHA {
		// A pinned commit cannot move.
		if strings.EqualFold(ref, commit) {
			return RemoteLatest, ref, ""
		}
		return RemoteBehind, ref, ""
	}
	if err := CheckRepo(repo); err != nil {
		return RemoteUnknown, "", err.Error()
	}
	fetchRepo, _, err := resolveRepo(repo)
	if err != nil {
		return RemoteUnknown, "", err.Error()
	}
	gitBin, err := lookGit()
	if err != nil {
		return RemoteUnknown, "", "git을 찾을 수 없음"
	}
	// ls-remote filters by pattern, so the peeled line of an annotated tag
	// (refs/tags/<ref>^{}) is only listed when asked for explicitly.
	out, err := runGit(ctx, gitBin, gitCall{Args: []string{"ls-remote"}, Pos: []string{fetchRepo, ref, ref + "^{}"}, Timeout: gitLsRemoteTimeout})
	if err != nil {
		return RemoteUnknown, "", lsRemoteReason(err)
	}
	remote := pickLsRemote(out, ref)
	if remote == "" {
		return RemoteUnknown, "", "ref가 원격에 없음"
	}
	if strings.EqualFold(remote, commit) {
		return RemoteLatest, remote, ""
	}
	return RemoteBehind, remote, ""
}

// lsRemoteReason classifies a failed ls-remote for `config status`.
func lsRemoteReason(err error) string {
	var ge *gitError
	if !errors.As(err, &ge) {
		return err.Error()
	}
	switch classifyGit(ge.Stderr, ge.TimedOut) {
	case failNetwork:
		if ge.TimedOut {
			return "시간 초과"
		}
		return "연결 실패"
	case failAuth:
		return "인증 실패"
	case failTLS:
		return "서버 인증서 확인 실패"
	case failServer:
		return "저장소 서버 오류"
	case failRef:
		return "ref가 원격에 없음"
	}
	if l := gitReasons(RedactGitStderr(ge.Stderr)); l != "" {
		return l
	}
	return fmt.Sprint(ge.Err)
}

// pickLsRemote selects the commit of ref from ls-remote output, preferring
// a branch, then a peeled tag, then the tag object.
func pickLsRemote(out, ref string) string {
	refs := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 {
			refs[f[1]] = f[0]
		}
	}
	for _, name := range []string{"refs/heads/" + ref, "refs/tags/" + ref + "^{}", "refs/tags/" + ref, ref} {
		if c, ok := refs[name]; ok {
			return c
		}
	}
	return ""
}

// countManaged reads k9s/.dkctl-managed.json leniently: a JSON array, an
// object with a "files" array or map, or a plain object of path → value.
func countManaged(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var anyv any
	if json.Unmarshal(data, &anyv) != nil {
		return 0
	}
	switch v := anyv.(type) {
	case []any:
		return len(v)
	case map[string]any:
		if f, ok := v["files"]; ok {
			switch fv := f.(type) {
			case []any:
				return len(fv)
			case map[string]any:
				return len(fv)
			}
			return 0
		}
		return len(v)
	}
	return 0
}

func hasAnyFile(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return filepath.SkipAll
		}
		if !d.IsDir() {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// Stale warning policy (6.2.4).
const (
	staleAfter    = 7 * 24 * time.Hour
	staleInterval = 24 * time.Hour
)

// StaleWarning returns the "synced N days ago" line for interactive
// commands (use, clusters, tui) when the last sync is older than 7 days
// and the warning was not printed in the last 24 hours; it then records
// now in standard/.stale-warned. It returns "" otherwise (also when never
// synced). It must not be used on the eks token or kubectl paths.
func StaleWarning(p home.Paths, now time.Time) string {
	st, err := LoadState(p)
	if err != nil || st.SyncedAt.IsZero() {
		return ""
	}
	age := now.Sub(st.SyncedAt)
	if age <= staleAfter {
		return ""
	}
	if data, err := os.ReadFile(p.StaleWarned()); err == nil {
		if last, err := time.Parse(time.RFC3339, strings.TrimSpace(string(data))); err == nil {
			if d := now.Sub(last); d >= 0 && d < staleInterval {
				return ""
			}
		}
	}
	_ = fsutil.WriteFileAtomic(p.StaleWarned(), []byte(now.UTC().Format(time.RFC3339)+"\n"), home.FilePerm)
	return fmt.Sprintf("표준 설정이 %d일 전에 동기화되었습니다. 'dkctl config sync'를 권장합니다.", int(age.Hours()/24))
}
