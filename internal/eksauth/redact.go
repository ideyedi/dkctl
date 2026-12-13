// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

import (
	"regexp"
	"strings"
)

// redactedValue replaces a scrubbed secret.
const redactedValue = "***"

// secretValueREs match a secret-bearing key and its value in free-form text
// such as a service error message quoting a SigV4 canonical request or a
// presigned URL. Group 1 (the key and separator) is kept, the value is
// replaced.
var secretValueREs = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(x-amz-security-token\s*[:=]\s*)[^\s&"',;<>]+`),
	regexp.MustCompile(`(?i)(x-amz-signature\s*[:=]\s*)[^\s&"',;<>]+`),
	regexp.MustCompile(`(?i)(x-amz-credential\s*[:=]\s*)[^\s&"',;<>]+`),
	regexp.MustCompile(`(?i)(\bsignature\s*=\s*)[0-9a-f]{16,}`),
	regexp.MustCompile(`(?i)(\b(?:aws_)?(?:secret_?access_?key|session_?token)["']?\s*[:=]\s*["']?)[^\s&"',;<>]+`),
}

// base64RunRE finds candidate base64 runs (session tokens, secret keys).
var base64RunRE = regexp.MustCompile(`[A-Za-z0-9+/]{32,}={0,2}`)

// encodedRunRE finds candidate runs of URL-encoded base64: a token whose
// '+', '/' and '=' became %2B, %2F and %3D (an endpoint echoing a query
// string without its key name) is split into short pieces that
// base64RunRE alone misses.
var encodedRunRE = regexp.MustCompile(`(?:[A-Za-z0-9+/=]|%(?:2[BbFf]|3[Dd]))+`)

// percentDecoder decodes the escapes encodedRunRE accepts.
var percentDecoder = strings.NewReplacer("%2B", "+", "%2b", "+", "%2F", "/", "%2f", "/", "%3D", "=", "%3d", "=")

// accessKeyIDRE matches AWS access key ids that SDK errors may quote
// (e.g. in a SignatureDoesNotMatch string-to-sign).
var accessKeyIDRE = regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{12,}\b`)

// RedactSecrets scrubs AWS secrets from free-form text before it is shown
// or logged (12.4): values of x-amz-security-token, X-Amz-Signature,
// X-Amz-Credential, SigV4 signatures and secret key / session token
// assignments, long base64 runs (session tokens, secret keys), also when
// URL-encoded, and the middle of access key ids.
func RedactSecrets(s string) string {
	for _, re := range secretValueREs {
		s = re.ReplaceAllString(s, "${1}"+redactedValue)
	}
	// Key ids first: their masked form breaks the base64 run they may
	// start (a SigV4 credential scope "AKIA…/20261212/us-east-1/…").
	s = accessKeyIDRE.ReplaceAllStringFunc(s, RedactAccessKeyID)
	// URL-encoded runs before plain ones: scrubbing a plain piece first
	// would break the encoded run into pieces too short to recognise.
	s = encodedRunRE.ReplaceAllStringFunc(s, func(run string) string {
		if !strings.Contains(run, "%") {
			return run
		}
		dec := percentDecoder.Replace(run)
		if len(dec) >= 32 && looksLikeSecret(dec) {
			return redactedValue
		}
		return run
	})
	return base64RunRE.ReplaceAllStringFunc(s, func(run string) string {
		if looksLikeSecret(run) {
			return redactedValue
		}
		return run
	})
}

// looksLikeSecret tells a random base64 run (a session token or secret key
// mixes upper and lower case letters and digits, with long stretches
// between slashes) from text such as a file path, whose slash-separated
// parts are short words.
func looksLikeSecret(run string) bool {
	var upper, lower, digit bool
	for _, r := range run {
		switch {
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= '0' && r <= '9':
			digit = true
		}
	}
	if !upper || !lower || !digit {
		return false
	}
	longest := 0
	for _, part := range strings.Split(run, "/") {
		longest = max(longest, len(part))
	}
	return longest >= 16
}
