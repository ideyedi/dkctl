// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/logx"
)

const (
	cacheFormatVersion = 1
	// tokenReuseMin: a cached token is reused when at least this much
	// validity is left.
	tokenReuseMin = 60 * time.Second
	// credsReuseMin: cached MFA credentials are reused when at least this
	// much validity is left.
	credsReuseMin = 5 * time.Minute
	tokenLockWait = 10 * time.Second
	mfaLockWait   = 130 * time.Second
)

func hashKey(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// TokenCachePath is cache/eks/<sha256(profile|eksName|region)>.json.
func TokenCachePath(p home.Paths, profile, eksName, region string) string {
	return filepath.Join(p.EKSCacheDir(), hashKey(profile+"|"+eksName+"|"+region)+".json")
}

// CredsCachePath is cache/aws/<sha256(profile)>.json.
func CredsCachePath(p home.Paths, profile string) string {
	return filepath.Join(p.AWSCacheDir(), hashKey(profile)+".json")
}

// mfaLockPath is cache/aws/<sha256(profile)>.lock.
func mfaLockPath(p home.Paths, profile string) string {
	return filepath.Join(p.AWSCacheDir(), hashKey(profile)+".lock")
}

type tokenEntry struct {
	FormatVersion int       `json:"formatVersion"`
	Token         string    `json:"token"`
	Expiration    time.Time `json:"expiration"`
	Profile       string    `json:"profile"`
	EKSName       string    `json:"eksName"`
	Region        string    `json:"region"`
	CreatedAt     time.Time `json:"createdAt"`
}

type credsEntry struct {
	FormatVersion   int       `json:"formatVersion"`
	Profile         string    `json:"profile"`
	AccessKeyID     string    `json:"accessKeyId"`
	SecretAccessKey string    `json:"secretAccessKey"`
	SessionToken    string    `json:"sessionToken"`
	Expires         time.Time `json:"expires"`
}

// cacheStore reads and writes the token and credential caches with the
// spec 5.5.1/6.1.6 protections. A disabled store never touches the disk.
type cacheStore struct {
	enabled bool
	// stderr receives the untrusted-file notice (nil: none).
	stderr io.Writer
}

// newCacheStore verifies that the dkctl home and cache directories are
// owned by the current user and not group/other writable, and that neither
// cache/ nor cache/eks or cache/aws is a symlink, then creates the cache
// directories.
// The home is checked before anything is created in it. Otherwise caching
// is disabled for this run and a warning is written to stderr.
func newCacheStore(p home.Paths, stderr io.Writer) *cacheStore {
	if _, err := os.Stat(p.Root); err == nil {
		if err := dirSecure(p.Root); err != nil {
			fmt.Fprintf(stderr, "경고: dkctl 홈 디렉터리가 안전하지 않아 토큰·자격증명 캐시를 쓰지 않습니다: %v. 다른 사용자가 kubeconfig의 exec 명령과 k9s 플러그인 설정도 바꿀 수 있으니 소유자와 권한(0700)을 확인하세요.\n", err)
			return &cacheStore{}
		}
	}
	if link, _ := cacheSymlink(p.CacheDir(), p.EKSCacheDir(), p.AWSCacheDir()); link != "" {
		fmt.Fprintf(stderr, "경고: 캐시 디렉터리가 심볼릭 링크라 토큰·자격증명 캐시를 쓰지 않습니다: %s\n", link)
		return &cacheStore{}
	}
	for _, d := range []string{p.EKSCacheDir(), p.AWSCacheDir()} {
		if err := fsutil.EnsureDir(d); err != nil {
			fmt.Fprintf(stderr, "경고: 캐시 디렉터리를 만들 수 없어 토큰·자격증명 캐시를 쓰지 않습니다: %v\n", err)
			return &cacheStore{}
		}
	}
	for _, d := range []string{p.Root, p.CacheDir(), p.EKSCacheDir(), p.AWSCacheDir()} {
		if err := dirSecure(d); err != nil {
			fmt.Fprintf(stderr, "경고: dkctl 홈 또는 캐시 디렉터리가 안전하지 않아 토큰·자격증명 캐시를 쓰지 않습니다: %v\n", err)
			return &cacheStore{}
		}
	}
	return &cacheStore{enabled: true, stderr: stderr}
}

// read loads path into v. Untrusted, corrupt or unknown-format files are
// deleted and reported as a miss.
func (c *cacheStore) read(path string, v any) bool {
	if c == nil || !c.enabled {
		return false
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if !fileSecure(fi) {
		if c.stderr != nil {
			fmt.Fprintf(c.stderr, "경고: 안전하지 않은 캐시 파일을 무시했습니다: %s\n", path)
		}
		c.remove(path)
		return false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	plain, err := unprotect(raw)
	if err != nil {
		logx.Debug("discarding undecryptable cache file", "path", path)
		c.remove(path)
		return false
	}
	var hdr struct {
		FormatVersion int `json:"formatVersion"`
	}
	if err := json.Unmarshal(plain, &hdr); err != nil || hdr.FormatVersion != cacheFormatVersion {
		logx.Debug("discarding cache file with unknown format", "path", path)
		c.remove(path)
		return false
	}
	if err := json.Unmarshal(plain, v); err != nil {
		c.remove(path)
		return false
	}
	return true
}

func (c *cacheStore) write(path string, v any) error {
	if c == nil || !c.enabled {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	enc, err := protect(b)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, enc, home.FilePerm)
}

func (c *cacheStore) remove(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		logx.Debug("cache remove failed", "path", path, "err", err)
	}
}

// fileCredsProvider adds a file cache in front of an MFA assume-role
// credentials provider, so that the MFA code is asked once per session
// across kubectl processes rather than once per process.
type fileCredsProvider struct {
	inner    aws.CredentialsProvider
	store    *cacheStore
	path     string
	lockPath string
	profile  string
	now      func() time.Time
	// stderr receives the notice when another process holds the MFA lock.
	stderr io.Writer
}

func (f *fileCredsProvider) load() (aws.Credentials, bool) {
	var e credsEntry
	if !f.store.read(f.path, &e) || e.Profile != f.profile {
		return aws.Credentials{}, false
	}
	if e.Expires.Sub(f.now()) < credsReuseMin {
		return aws.Credentials{}, false
	}
	return aws.Credentials{
		AccessKeyID:     e.AccessKeyID,
		SecretAccessKey: e.SecretAccessKey,
		SessionToken:    e.SessionToken,
		CanExpire:       true,
		Expires:         e.Expires,
		Source:          "dkctl-cache",
	}, true
}

// Retrieve implements aws.CredentialsProvider.
func (f *fileCredsProvider) Retrieve(ctx context.Context) (aws.Credentials, error) {
	if c, ok := f.load(); ok {
		logx.Debug("credential cache hit", "profile", f.profile, "accessKeyId", RedactAccessKeyID(c.AccessKeyID))
		return c, nil
	}
	if err := prepareLockFile(f.lockPath); err != nil {
		// A symlinked (or otherwise non-regular) lock file is never
		// opened: flock would create its target outside the dkctl home.
		// Ask for the code without the cross-process cache.
		lockFileWarning(f.stderr, err)
		return f.inner.Retrieve(ctx)
	}
	lock, err := fsutil.AcquireLock(f.lockPath, 0)
	if errors.Is(err, fsutil.ErrLockTimeout) {
		if f.stderr != nil {
			fmt.Fprintf(f.stderr, "다른 dkctl 프로세스의 MFA 입력을 기다리는 중... (최대 %d초)\n", int(mfaLockWait.Seconds()))
		}
		lock, err = fsutil.AcquireLock(f.lockPath, mfaLockWait)
	}
	if err != nil {
		return aws.Credentials{}, fmt.Errorf("다른 dkctl 프로세스가 MFA 입력을 기다리고 있습니다(잠금 %s): %w", f.lockPath, err)
	}
	defer lock.Unlock()
	// Another process may have issued credentials while we waited.
	if c, ok := f.load(); ok {
		logx.Debug("credential cache hit after lock", "profile", f.profile)
		return c, nil
	}
	c, err := f.inner.Retrieve(ctx)
	if err != nil {
		return c, err
	}
	if c.CanExpire && !c.Expires.IsZero() {
		e := credsEntry{
			FormatVersion:   cacheFormatVersion,
			Profile:         f.profile,
			AccessKeyID:     c.AccessKeyID,
			SecretAccessKey: c.SecretAccessKey,
			SessionToken:    c.SessionToken,
			Expires:         c.Expires.UTC(),
		}
		if err := f.store.write(f.path, e); err != nil {
			logx.Warn("credential cache write failed", "err", err)
		}
	}
	return c, nil
}

// cacheSymlink returns the first of dirs that is a symlink (or, on
// Windows, a junction), with its resolved target. Cache directories are
// never followed: tokens would be written outside the dkctl home, and
// clearing would remove only the link.
func cacheSymlink(dirs ...string) (link, target string) {
	for _, d := range dirs {
		fi, err := os.Lstat(d)
		if err != nil || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
			continue
		}
		t, err := filepath.EvalSymlinks(d)
		if err != nil {
			t, _ = os.Readlink(d)
		}
		return d, t
	}
	return "", ""
}

// symlinkedCacheError is the error of a cache clear that found a
// symlinked cache directory and removed nothing.
func symlinkedCacheError(link, target string) error {
	return fmt.Errorf("캐시 디렉터리가 심볼릭 링크라 지우지 않았습니다: %s -> %s. 링크 대상의 캐시 파일을 직접 지우고 링크를 없앤 뒤 다시 실행하세요", link, target)
}

// cacheDirs are cache/ and its subdirectories, outermost first.
func cacheDirs(p home.Paths) []string {
	return []string{p.CacheDir(), p.EKSCacheDir(), p.AWSCacheDir(), p.KubeCacheDir()}
}

// errNotRegularLock is returned by prepareLockFile for a lock path that
// exists but is not a regular file.
var errNotRegularLock = errors.New("잠금 파일이 일반 파일이 아닙니다")

// lockPathError names the refused lock file.
type lockPathError struct{ path string }

func (e *lockPathError) Error() string {
	return fmt.Sprintf("잠금 파일이 일반 파일이 아니라 사용하지 않습니다(심볼릭 링크 등): %s. 'dkctl cache clear'를 실행하거나 이 항목을 직접 지우세요", e.path)
}
func (e *lockPathError) Unwrap() error { return errNotRegularLock }

// prepareLockFile makes sure path is a regular file before it is handed to
// fsutil.AcquireLock, which opens it with O_CREATE and so would follow a
// symlink and create (or lock) a file outside the dkctl home. A missing
// lock file is created with O_EXCL, which never follows a symlink. An
// existing symlink, directory, FIFO or other non-regular entry is refused
// with a *lockPathError (errNotRegularLock).
func prepareLockFile(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, home.FilePerm)
	if err == nil {
		return f.Close()
	}
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return &lockPathError{path: path}
	}
	return nil
}

// lockFileWarning prints a refused lock file on w; other errors (the lock
// directory vanished, ...) are only logged.
func lockFileWarning(w io.Writer, err error) {
	if errors.Is(err, errNotRegularLock) && w != nil {
		fmt.Fprintf(w, "경고: %v\n", err)
		return
	}
	logx.Debug("lock file unavailable", "err", err)
}

// ClearResult is what a cache clear removed.
type ClearResult struct {
	// Files is the number of removed token and credential cache files.
	Files int
	// Links are symlinks (or other non-regular entries) found where a
	// cache or lock file belongs, as "link -> target". The links
	// themselves were removed; their targets were not touched.
	Links []string
}

// ClearAll removes everything under the dkctl cache directory. A symlinked
// cache/ or cache/eks, cache/aws or cache/kube is not followed: removing
// only the link would leave the tokens in its target, so ClearAll removes
// nothing, fails and names the target.
func ClearAll(p home.Paths) error {
	_, err := ClearAllResult(p)
	return err
}

// ClearAllResult is ClearAll, and also reports the symlinks found in
// cache/eks and cache/aws (they are removed as links, never followed).
func ClearAllResult(p home.Paths) (ClearResult, error) {
	var r ClearResult
	if link, target := cacheSymlink(cacheDirs(p)...); link != "" {
		return r, symlinkedCacheError(link, target)
	}
	for _, d := range []string{p.EKSCacheDir(), p.AWSCacheDir()} {
		ents, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range ents {
			path := filepath.Join(d, e.Name())
			switch {
			case e.Type().IsRegular():
				if filepath.Ext(e.Name()) == ".json" {
					r.Files++
				}
			case e.Type()&os.ModeSymlink != 0:
				r.Links = append(r.Links, linkDesc(path))
			}
		}
	}
	if err := os.RemoveAll(p.CacheDir()); err != nil {
		return r, err
	}
	return r, nil
}

// linkDesc is "link -> target" for a symlink.
func linkDesc(path string) string {
	t, err := os.Readlink(path)
	if err != nil {
		return path
	}
	return path + " -> " + t
}

// CacheTarget identifies the caches of one kubeconfig user (profile,
// EKS cluster name and region).
type CacheTarget struct {
	Profile string
	EKSName string
	Region  string
}

// ClearTargets removes the token caches of the targets and the credential
// caches of their profiles. Their lock files stay: another dkctl process
// may hold one (e.g. while it waits for MFA input), and removing the file
// would let the next process lock a new inode and run alongside it. It
// returns the number of
// removed cache files; symlinks found in their place are removed but not
// counted (see ClearTargetsResult). Like ClearAll it refuses symlinked
// cache directories.
func ClearTargets(p home.Paths, targets []CacheTarget) (int, error) {
	r, err := ClearTargetsResult(p, targets)
	return r.Files, err
}

// ClearTargetsResult is ClearTargets with the symlinks reported apart from
// the removed cache files. A symlink in place of a cache or lock file is
// removed as a link (its target is not touched); any other non-regular
// entry (a directory, FIFO, ...) is left alone and reported as an error.
func ClearTargetsResult(p home.Paths, targets []CacheTarget) (ClearResult, error) {
	var r ClearResult
	if link, target := cacheSymlink(cacheDirs(p)...); link != "" {
		return r, symlinkedCacheError(link, target)
	}
	var errs []error
	seen := map[string]bool{}
	// rm removes a cache file (count) or, for a lock file (!count), only a
	// symlink in its place: a regular lock file is kept.
	rm := func(path string, count bool) {
		if seen[path] {
			return
		}
		seen[path] = true
		fi, err := os.Lstat(path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			return
		}
		switch {
		case fi.Mode().IsRegular():
			if !count {
				return
			}
		case fi.Mode()&os.ModeSymlink != 0:
			desc := linkDesc(path)
			if err := os.Remove(path); err != nil {
				errs = append(errs, err)
				return
			}
			r.Links = append(r.Links, desc)
			return
		default:
			errs = append(errs, fmt.Errorf("일반 파일이 아니라 지우지 않았습니다: %s", path))
			return
		}
		if err := os.Remove(path); err == nil {
			if count {
				r.Files++
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for _, t := range targets {
		tp := TokenCachePath(p, t.Profile, t.EKSName, t.Region)
		rm(tp, true)
		rm(tp+".lock", false)
		rm(CredsCachePath(p, t.Profile), true)
		rm(mfaLockPath(p, t.Profile), false)
	}
	return r, errors.Join(errs...)
}
