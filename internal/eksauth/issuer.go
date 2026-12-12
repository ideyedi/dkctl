// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package eksauth issues EKS bearer tokens for the `dkctl eks token` exec
// credential plugin: presigning with aws-sdk-go-v2, a file token cache, a
// file credential cache for MFA assume-role profiles, and an MFA prompt on
// stderr.
package eksauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/processcreds"
	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go/logging"
	"golang.org/x/term"

	"github.com/ideyedi/dkctl/internal/awsprof"
	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/logx"
)

// EnvNonInteractive disables every prompt when set to "1".
const EnvNonInteractive = "DKCTL_NONINTERACTIVE"

const (
	// minTokenValidity: tokens (and the credentials behind them) must be
	// valid at least this long, otherwise credentials are refreshed.
	minTokenValidity = 2 * time.Minute
	// defaultRoleDuration is requested for assume-role sessions when the
	// profile has no duration_seconds.
	defaultRoleDuration = time.Hour
)

// Error kinds, usable with errors.Is.
var (
	ErrProfileNotFound = errors.New("aws profile not found")
	ErrSSOExpired      = errors.New("sso session expired")
	ErrMFARequired     = errors.New("mfa required but non-interactive")
	ErrCredsTooShort   = errors.New("credentials expire too soon")
	ErrCredentials     = errors.New("credentials unavailable")
)

// UserError carries the message shown to the user and the error kind.
type UserError struct {
	Kind error
	Msg  string
	Err  error
}

func (e *UserError) Error() string { return e.Msg }

// Unwrap exposes both the kind and the cause.
func (e *UserError) Unwrap() []error {
	if e.Err == nil {
		return []error{e.Kind}
	}
	return []error{e.Kind, e.Err}
}

// Request identifies the token to issue.
type Request struct {
	EKSName string
	Region  string
	Profile string
	// Cluster is the dkctl cluster name used in hints ("dkctl login
	// <cluster>"); defaults to EKSName.
	Cluster string
}

func (r Request) cluster() string {
	if r.Cluster != "" {
		return r.Cluster
	}
	return r.EKSName
}

// Token is an issued token.
type Token struct {
	Value      string
	Expiration time.Time
	FromCache  bool
}

// LoadConfigFunc matches config.LoadDefaultConfig.
type LoadConfigFunc func(ctx context.Context, optFns ...func(*config.LoadOptions) error) (aws.Config, error)

// Issuer issues tokens. Zero-value fields get production defaults.
type Issuer struct {
	Paths      home.Paths
	ExecInfo   ExecInfo
	Now        func() time.Time
	Stdin      io.Reader
	Stderr     io.Writer
	IsTerminal func() bool
	Getenv     func(string) string
	// AWSFiles overrides the shared config/credential files (nil: SDK
	// defaults, honouring AWS_CONFIG_FILE / AWS_SHARED_CREDENTIALS_FILE).
	AWSFiles *awsprof.Files
	// LoadConfig defaults to config.LoadDefaultConfig.
	LoadConfig LoadConfigFunc
	// STSOptions customise the STS client used for presigning and
	// GetCallerIdentity.
	STSOptions []STSOptionsFunc
	// DisableCache turns off both file caches.
	DisableCache bool
	// MFATimeout overrides the 120s MFA input timeout (tests).
	MFATimeout time.Duration

	store *cacheStore
}

func (i *Issuer) defaults() {
	if i.Now == nil {
		i.Now = time.Now
	}
	if i.Stdin == nil {
		i.Stdin = os.Stdin
	}
	if i.Stderr == nil {
		i.Stderr = os.Stderr
	}
	if i.IsTerminal == nil {
		i.IsTerminal = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) } //nolint:gosec // fd fits int
	}
	if i.Getenv == nil {
		i.Getenv = os.Getenv
	}
	if i.LoadConfig == nil {
		i.LoadConfig = config.LoadDefaultConfig
	}
	if i.ExecInfo.APIVersion == "" {
		i.ExecInfo.APIVersion = DefaultExecAPIVersion
	}
	if i.store == nil {
		if i.DisableCache {
			i.store = &cacheStore{}
		} else {
			i.store = newCacheStore(i.Paths, i.Stderr)
		}
	}
}

// Interactive reports whether prompts are allowed: not when
// DKCTL_NONINTERACTIVE=1, not when KUBERNETES_EXEC_INFO says
// spec.interactive=false, and only when stdin is a terminal.
func (i *Issuer) Interactive() bool {
	i.defaults()
	if i.Getenv(EnvNonInteractive) == "1" {
		return false
	}
	if i.ExecInfo.Interactive != nil && !*i.ExecInfo.Interactive {
		return false
	}
	return i.IsTerminal()
}

func (i *Issuer) awsFiles() awsprof.Files {
	if i.AWSFiles != nil {
		return *i.AWSFiles
	}
	return awsprof.DefaultFiles()
}

// ResolveProfile classifies profile, mapping lookup failures to user
// errors.
func (i *Issuer) ResolveProfile(profile string) (*awsprof.Resolution, error) {
	set, err := awsprof.Load(i.awsFiles())
	if err != nil {
		return nil, &UserError{Kind: ErrCredentials, Msg: err.Error(), Err: err}
	}
	res, err := set.Resolve(profile)
	if err != nil {
		var pe *awsprof.ProfileNotFoundError
		if errors.As(err, &pe) {
			return nil, &UserError{Kind: ErrProfileNotFound, Err: err,
				Msg: pe.Error() + ". 'dkctl auth profiles'로 필요한 프로필을 확인하세요."}
		}
		return nil, &UserError{Kind: ErrCredentials, Msg: err.Error(), Err: err}
	}
	return res, nil
}

// loadConfig builds an aws.Config for profile. MFA assume-role profiles
// get the file credential cache in front of the SDK provider.
func (i *Issuer) loadConfig(ctx context.Context, profile, region string, res *awsprof.Resolution) (aws.Config, error) {
	p := &prompter{stdin: i.Stdin, stderr: i.Stderr, interactive: i.Interactive, serial: res.MFASerial, timeout: i.MFATimeout}
	opts := []func(*config.LoadOptions) error{
		config.WithSharedConfigProfile(profile),
		config.WithRegion(region),
		config.WithClientLogMode(0),
		config.WithLogger(logging.Nop{}),
		config.WithAssumeRoleCredentialOptions(func(o *stscreds.AssumeRoleOptions) {
			o.TokenProvider = p.Token
			if d, ok := res.RoleDurations[o.RoleARN]; ok {
				o.Duration = d
			} else {
				o.Duration = defaultRoleDuration
			}
		}),
	}
	if i.AWSFiles != nil {
		opts = append(opts,
			config.WithSharedConfigFiles([]string{i.AWSFiles.Config}),
			config.WithSharedCredentialsFiles([]string{i.AWSFiles.Credentials}))
	}
	cfg, err := i.LoadConfig(ctx, opts...)
	if err != nil {
		return cfg, err
	}
	cfg.ClientLogMode = 0
	if res.Kind == awsprof.KindAssumeRoleMFA && i.store.enabled {
		cfg.Credentials = aws.NewCredentialsCache(&fileCredsProvider{
			inner:    cfg.Credentials,
			store:    i.store,
			path:     CredsCachePath(i.Paths, profile),
			lockPath: mfaLockPath(i.Paths, profile),
			profile:  profile,
			now:      i.Now,
		})
	}
	return cfg, nil
}

// classify maps SDK errors to user-facing errors.
func (i *Issuer) classify(err error, req Request, res *awsprof.Resolution) error {
	var ue *UserError
	if errors.As(err, &ue) {
		return err
	}
	switch {
	case errors.Is(err, errMFANonInteractive):
		return &UserError{Kind: ErrMFARequired, Err: err,
			Msg: fmt.Sprintf("MFA 입력이 필요하지만 대화형 터미널이 아닙니다. 먼저 'dkctl login %s'를 실행하세요.", req.cluster())}
	}
	if isSSOSessionError(err, res) {
		root := req.Profile
		if res != nil && res.Root != "" {
			root = res.Root
		}
		return &UserError{Kind: ErrSSOExpired, Err: err,
			Msg: fmt.Sprintf("SSO 세션이 만료되었습니다. 'dkctl login %s' 또는 'aws sso login --profile %s'를 실행하세요.", req.cluster(), root)}
	}
	var pne config.SharedConfigProfileNotExistError
	var sae config.SharedConfigAssumeRoleError
	if errors.As(err, &sae) {
		return &UserError{Kind: ErrProfileNotFound, Err: err,
			Msg: fmt.Sprintf("AWS 프로필 '%s'의 source_profile '%s'를 사용할 수 없습니다. 'dkctl auth profiles'로 필요한 프로필을 확인하세요.", req.Profile, sae.Profile)}
	}
	if errors.As(err, &pne) {
		return &UserError{Kind: ErrProfileNotFound, Err: err,
			Msg: fmt.Sprintf("AWS 프로필 '%s'가 없습니다. 'dkctl auth profiles'로 필요한 프로필을 확인하세요.", req.Profile)}
	}
	var pe *processcreds.ProviderError
	if errors.As(err, &pe) || mayContainSecret(err.Error()) {
		return credentialProcessError(req.Profile, err)
	}
	return &UserError{Kind: ErrCredentials, Err: err,
		Msg: fmt.Sprintf("AWS 자격증명을 가져오지 못했습니다(프로필 %s): %v", req.Profile, err)}
}

// credentialProcessError builds the error for a failed credential_process.
// The SDK error text can embed the process's full stdout (including
// SecretAccessKey and SessionToken) when the output does not parse, so
// neither the message nor the cause chain carries it (12.4). Only the exit
// status or a timeout, which never contain process output, is kept.
func credentialProcessError(profile string, err error) error {
	detail := "출력을 해석하지 못했거나 필수 값이 없습니다"
	cause := errCredentialProcess
	var pe *processcreds.ProviderError
	var ee *exec.ExitError
	switch {
	case errors.As(err, &pe) && pe.Err != nil && strings.HasPrefix(pe.Err.Error(), "credential process timed out"):
		// Only the SDK's fixed prefix is inspected; the text is not shown.
		detail = "명령 실행 시간이 초과되었습니다"
		cause = fmt.Errorf("%w: timed out", errCredentialProcess)
	case errors.As(err, &ee):
		detail = fmt.Sprintf("명령이 실패했습니다(종료 코드 %d)", ee.ExitCode())
		cause = fmt.Errorf("%w: exit code %d", errCredentialProcess, ee.ExitCode())
	}
	return &UserError{Kind: ErrCredentials, Err: cause,
		Msg: fmt.Sprintf("AWS 자격증명을 가져오지 못했습니다(프로필 %s): credential_process %s. 명령을 직접 실행해 출력(Version 1 JSON, Expiration은 RFC3339)을 확인하세요.", profile, detail)}
}

// mayContainSecret is a safety net for SDK errors that embed process
// output without wrapping a *processcreds.ProviderError.
func mayContainSecret(msg string) bool {
	return strings.Contains(msg, "SecretAccessKey") || strings.Contains(msg, "SessionToken") || strings.Contains(msg, "process output")
}

// errCredentialProcess is the sanitized cause of credential_process failures.
var errCredentialProcess = errors.New("credential_process failed")

// isSSOSessionError: legacy SSO profiles fail with *ssocreds.InvalidTokenError;
// sso_session profiles return the token cache error unwrapped (missing file
// wraps fs.ErrNotExist, an unrefreshable token says "SSO token").
func isSSOSessionError(err error, res *awsprof.Resolution) bool {
	var ite *ssocreds.InvalidTokenError
	if errors.As(err, &ite) {
		return true
	}
	if res == nil || res.Kind != awsprof.KindSSO {
		return false
	}
	return errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "SSO token") || strings.Contains(err.Error(), "SSO session")
}

// credentials loads a config and retrieves its credentials.
func (i *Issuer) credentials(ctx context.Context, req Request, res *awsprof.Resolution) (aws.Config, aws.Credentials, error) {
	cfg, err := i.loadConfig(ctx, req.Profile, req.Region, res)
	if err != nil {
		return cfg, aws.Credentials{}, i.classify(err, req, res)
	}
	c, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return cfg, c, i.classify(err, req, res)
	}
	return cfg, c, nil
}

// freshCredentials returns credentials valid long enough for a token,
// refreshing once (MFA: discard the credential cache and prompt again;
// others: new SDK providers) when they are about to expire.
func (i *Issuer) freshCredentials(ctx context.Context, req Request, res *awsprof.Resolution) (aws.Config, aws.Credentials, error) {
	cfg, c, err := i.credentials(ctx, req, res)
	if err != nil {
		return cfg, c, err
	}
	if !Expiration(i.Now(), c.CanExpire, c.Expires).Before(i.Now().Add(minTokenValidity)) {
		return cfg, c, nil
	}
	logx.Debug("credentials expire soon, refreshing", "profile", req.Profile, "expires", c.Expires)
	if res.Kind == awsprof.KindAssumeRoleMFA {
		i.store.remove(CredsCachePath(i.Paths, req.Profile))
	}
	cfg, c, err = i.credentials(ctx, req, res)
	if err != nil {
		return cfg, c, err
	}
	if Expiration(i.Now(), c.CanExpire, c.Expires).Before(i.Now().Add(minTokenValidity)) {
		left := int(c.Expires.Sub(i.Now()).Seconds())
		return cfg, c, &UserError{Kind: ErrCredsTooShort,
			Msg: fmt.Sprintf("AWS 자격증명의 남은 유효시간이 너무 짧습니다(%d초). 'dkctl login %s'로 다시 로그인하세요.", left, req.cluster())}
	}
	return cfg, c, nil
}

// Token returns a cached token with at least 60s left or issues a new one.
func (i *Issuer) Token(ctx context.Context, req Request) (Token, error) {
	i.defaults()
	path := TokenCachePath(i.Paths, req.Profile, req.EKSName, req.Region)
	if i.store.enabled {
		lock, err := fsutil.AcquireLock(path+".lock", tokenLockWait)
		if err != nil {
			// Another process holds it (possibly waiting for MFA input):
			// continue without the token cache lock.
			logx.Debug("token cache lock unavailable", "err", err)
		} else {
			defer lock.Unlock()
		}
		var e tokenEntry
		if i.store.read(path, &e) && e.Profile == req.Profile && e.EKSName == req.EKSName && e.Region == req.Region &&
			e.Expiration.Sub(i.Now()) >= tokenReuseMin {
			logx.Debug("token cache hit", "token", TokenFingerprint(e.Token), "expiration", e.Expiration)
			return Token{Value: e.Token, Expiration: e.Expiration, FromCache: true}, nil
		}
	}
	res, err := i.ResolveProfile(req.Profile)
	if err != nil {
		return Token{}, err
	}
	cfg, c, err := i.freshCredentials(ctx, req, res)
	if err != nil {
		return Token{}, err
	}
	signedAt := i.Now()
	tok, err := Presign(ctx, cfg, req.EKSName, i.STSOptions...)
	if err != nil {
		return Token{}, i.classify(err, req, res)
	}
	exp := Expiration(signedAt, c.CanExpire, c.Expires)
	logx.Debug("token issued", "token", TokenFingerprint(tok), "expiration", exp, "accessKeyId", RedactAccessKeyID(c.AccessKeyID))
	if err := i.store.write(path, tokenEntry{
		FormatVersion: cacheFormatVersion,
		Token:         tok,
		Expiration:    exp,
		Profile:       req.Profile,
		EKSName:       req.EKSName,
		Region:        req.Region,
		CreatedAt:     signedAt.UTC(),
	}); err != nil {
		logx.Warn("token cache write failed", "err", err)
	}
	return Token{Value: tok, Expiration: exp}, nil
}

// Credentials retrieves (and, for MFA profiles, caches) credentials for
// profile. With force, the credential cache is discarded first so that a
// new MFA assume-role happens. Used by `dkctl login`.
func (i *Issuer) Credentials(ctx context.Context, req Request, force bool) (aws.Credentials, *awsprof.Resolution, error) {
	i.defaults()
	res, err := i.ResolveProfile(req.Profile)
	if err != nil {
		return aws.Credentials{}, nil, err
	}
	if force && res.Kind == awsprof.KindAssumeRoleMFA {
		i.store.remove(CredsCachePath(i.Paths, req.Profile))
	}
	_, c, err := i.freshCredentials(ctx, req, res)
	return c, res, err
}

// CallerIdentity calls sts:GetCallerIdentity with profile's credentials.
func (i *Issuer) CallerIdentity(ctx context.Context, req Request) (*sts.GetCallerIdentityOutput, error) {
	i.defaults()
	res, err := i.ResolveProfile(req.Profile)
	if err != nil {
		return nil, err
	}
	cfg, _, err := i.freshCredentials(ctx, req, res)
	if err != nil {
		return nil, err
	}
	client := sts.NewFromConfig(cfg, func(o *sts.Options) {
		o.ClientLogMode = 0
		for _, f := range i.STSOptions {
			f(o)
		}
	})
	out, err := client.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, i.classify(err, req, res)
	}
	return out, nil
}
