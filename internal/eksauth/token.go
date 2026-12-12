// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi
//
// The token format and presigning approach in this file are derived from
// aws-iam-authenticator pkg/token/token.go
// (https://github.com/kubernetes-sigs/aws-iam-authenticator),
// Copyright The Kubernetes Authors, licensed under the Apache License 2.0.
// Modified for dkctl: rewritten for aws-sdk-go-v2 (sts.PresignClient and
// smithy-go header middleware), different expiration handling.

package eksauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

const (
	// TokenPrefix is the prefix of EKS bearer tokens.
	TokenPrefix = "k8s-aws-v1." //nolint:gosec // token format prefix, not a credential
	// clusterIDHeader carries the EKS cluster name; it is signed.
	clusterIDHeader = "x-k8s-aws-id"
	// presignExpiresSeconds is sent as X-Amz-Expires. STS ignores it and
	// treats presigned GetCallerIdentity URLs as valid for 15 minutes from
	// X-Amz-Date (per aws-iam-authenticator).
	presignExpiresSeconds = "60"
	// tokenLifetime is how long dkctl advertises a token as valid (one
	// minute less than STS' 15 minutes).
	tokenLifetime = 14 * time.Minute
	// credsExpirySlack keeps the token expiration one minute before the
	// signing credentials expire.
	credsExpirySlack = time.Minute
)

// STSOptionsFunc customises the STS client used for presigning (tests,
// endpoint overrides).
type STSOptionsFunc = func(*sts.Options)

// Presign returns an EKS token for eksName: "k8s-aws-v1." followed by the
// unpadded base64url of a presigned sts:GetCallerIdentity URL that signs
// the x-k8s-aws-id header.
func Presign(ctx context.Context, cfg aws.Config, eksName string, optFns ...STSOptionsFunc) (string, error) {
	cfg.ClientLogMode = 0 // never log signing material
	client := sts.NewFromConfig(cfg, func(o *sts.Options) {
		o.ClientLogMode = 0
		for _, f := range optFns {
			f(o)
		}
	})
	presigner := sts.NewPresignClient(client)
	req, err := presigner.PresignGetCallerIdentity(ctx, &sts.GetCallerIdentityInput{},
		func(po *sts.PresignOptions) {
			po.ClientOptions = append(po.ClientOptions, func(o *sts.Options) {
				o.ClientLogMode = 0
				o.APIOptions = append(o.APIOptions,
					smithyhttp.SetHeaderValue(clusterIDHeader, eksName),
					smithyhttp.SetHeaderValue("X-Amz-Expires", presignExpiresSeconds))
			})
		})
	if err != nil {
		return "", err
	}
	return TokenPrefix + base64.RawURLEncoding.EncodeToString([]byte(req.URL)), nil
}

// Expiration computes min(signedAt+14m, credsExpires-1m). A zero
// credsExpires (credentials that do not expire) only uses the first term.
func Expiration(signedAt time.Time, canExpire bool, credsExpires time.Time) time.Time {
	exp := signedAt.Add(tokenLifetime)
	if canExpire && !credsExpires.IsZero() {
		if c := credsExpires.Add(-credsExpirySlack); c.Before(exp) {
			exp = c
		}
	}
	return exp.UTC().Truncate(time.Second)
}

// DecodeToken returns the presigned URL inside an EKS token (tests and
// diagnostics only; never print the result).
func DecodeToken(token string) (string, error) {
	if !strings.HasPrefix(token, TokenPrefix) {
		return "", fmt.Errorf("토큰 형식이 아닙니다")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, TokenPrefix))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// TokenFingerprint is the only allowed printable form of a token:
// "k8s-aws-v1.…(len=<N>, sha256:<first 8 hex>)".
func TokenFingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%s…(len=%d, sha256:%s)", TokenPrefix, len(token), hex.EncodeToString(sum[:])[:8])
}

// RedactAccessKeyID keeps the first 4 and last 4 characters.
func RedactAccessKeyID(id string) string {
	if len(id) <= 8 {
		return strings.Repeat("*", len(id))
	}
	return id[:4] + strings.Repeat("*", len(id)-8) + id[len(id)-4:]
}
