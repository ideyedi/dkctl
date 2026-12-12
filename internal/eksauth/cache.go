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
}

// newCacheStore creates the cache directories and verifies that the dkctl
// home and cache directories are owned by the current user and not
// group/other writable. Otherwise caching is disabled for this run and a
// warning is written to stderr.
func newCacheStore(p home.Paths, stderr io.Writer) *cacheStore {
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
	return &cacheStore{enabled: true}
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
		logx.Warn("ignoring untrusted cache file", "path", path)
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
	lock, err := fsutil.AcquireLock(f.lockPath, mfaLockWait)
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

// ClearAll removes everything under the dkctl cache directory.
func ClearAll(p home.Paths) error {
	if err := os.RemoveAll(p.CacheDir()); err != nil {
		return err
	}
	return nil
}

// CacheTarget identifies the caches of one kubeconfig user (profile,
// EKS cluster name and region).
type CacheTarget struct {
	Profile string
	EKSName string
	Region  string
}

// ClearTargets removes the token caches of the targets and the credential
// caches of their profiles (with lock files). It returns the number of
// removed files.
func ClearTargets(p home.Paths, targets []CacheTarget) (int, error) {
	n := 0
	var errs []error
	rm := func(path string) {
		if err := os.Remove(path); err == nil {
			n++
		} else if !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for _, t := range targets {
		tp := TokenCachePath(p, t.Profile, t.EKSName, t.Region)
		rm(tp)
		_ = os.Remove(tp + ".lock")
		rm(CredsCachePath(p, t.Profile))
		_ = os.Remove(mfaLockPath(p, t.Profile))
	}
	return n, errors.Join(errs...)
}
