// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const pgpSig = "-----BEGIN PGP SIGNATURE-----\n\niQEzBAABCAAdFiEEAAAAAAAAAAAAAAAAAAAAAAAAAAAFAmAAAAAACgkQAAAAAAAA\n=AAAA\n-----END PGP SIGNATURE-----"

// signedRaw returns the raw commit with a gpgsig header holding sig.
func signedRaw(raw, header, sig string) string {
	head, body, _ := strings.Cut(raw, "\n\n")
	lines := strings.Split(sig, "\n")
	return head + "\n" + header + " " + strings.Join(lines, "\n ") + "\n\n" + body
}

func TestCommitSignatureKind(t *testing.T) {
	base := "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor a <a@b> 1 +0000\ncommitter a <a@b> 1 +0000\n\nmsg\n"
	ssh := "-----BEGIN SSH SIGNATURE-----\nU1NIU0lH\n-----END SSH SIGNATURE-----"
	cases := map[string]struct {
		raw  string
		want sigKind
	}{
		"unsigned":            {base, sigNone},
		"ssh":                 {signedRaw(base, "gpgsig", ssh), sigSSH},
		"ssh sha256":          {signedRaw(base, "gpgsig-sha256", ssh), sigSSH},
		"pgp":                 {signedRaw(base, "gpgsig", pgpSig), sigOther},
		"x509":                {signedRaw(base, "gpgsig", "-----BEGIN SIGNED MESSAGE-----\nMIAG\n-----END SIGNED MESSAGE-----"), sigOther},
		"ssh and pgp":         {signedRaw(signedRaw(base, "gpgsig", ssh), "gpgsig-sha256", pgpSig), sigOther},
		"sig text in message": {base + "gpgsig " + ssh + "\n", sigNone},
		"crlf":                {strings.ReplaceAll(signedRaw(base, "gpgsig", ssh), "\n", "\r\n"), sigSSH},
	}
	for name, c := range cases {
		if got := commitSignatureKind(c.raw); got != c.want {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}

// TestVerifySignatureRejectsPGP checks that a commit carrying an OpenPGP
// signature is rejected even when the user's gpg reports a good signature:
// git verify-commit would otherwise ask gpg and ignore allowed_signers.
func TestVerifySignatureRejectsPGP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake gpg is a shell script")
	}
	gitBin := requireGitT(t)
	newHome(t)
	repo := newFixtureRepo(t)

	// Re-create HEAD with a PGP signature header.
	raw := gitT(t, repo, "cat-file", "commit", "HEAD") + "\n"
	signed := gitTIn(t, repo, []byte(signedRaw(raw, "gpgsig", pgpSig)), "hash-object", "-t", "commit", "-w", "--stdin")
	gitT(t, repo, "update-ref", "HEAD", signed)

	// A user gpg that vouches for any signature.
	fake := filepath.Join(t.TempDir(), "fake-gpg")
	script := "#!/bin/sh\ncat >/dev/null\n" +
		"echo '[GNUPG:] NEWSIG'\n" +
		"echo '[GNUPG:] GOODSIG 0123456789ABCDEF attacker'\n" +
		"echo '[GNUPG:] VALIDSIG 0123456789ABCDEF0123456789ABCDEF01234567 2026-01-01 0 4 0 1 10 00 0123456789ABCDEF0123456789ABCDEF01234567'\n" +
		"echo '[GNUPG:] TRUST_FULLY 0 pgp'\n" +
		"echo 'gpg: Good signature from \"attacker\"' >&2\nexit 0\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil { //nolint:gosec // G306: test helper must be executable
		t.Fatal(err)
	}
	isolateGitConfig(t, "[gpg]\n\tprogram = "+fake+"\n[gpg \"openpgp\"]\n\tprogram = "+fake+"\n")
	setAllowedSigners(t, []byte("owner namespaces=\"git\" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\n"))

	var stderr strings.Builder
	err := verifySignature(t.Context(), gitBin, repo, signed, &stderr)
	if ExitCodeOf(err) != ExitSignature || err.Error() != "표준 설정 서명 검증 실패: 커밋 "+signed {
		t.Fatalf("PGP-signed commit: got %v (stderr %q)", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "SSH 서명이 아닙니다") {
		t.Errorf("stderr: %q", stderr.String())
	}
}

func TestVerifySignatureRejectsUnsigned(t *testing.T) {
	gitBin := requireGitT(t)
	newHome(t)
	repo := newFixtureRepo(t)
	isolateGitConfig(t, "")
	setAllowedSigners(t, []byte("owner namespaces=\"git\" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\n"))
	head := gitT(t, repo, "rev-parse", "HEAD")
	var stderr strings.Builder
	err := verifySignature(t.Context(), gitBin, repo, head, &stderr)
	if ExitCodeOf(err) != ExitSignature || !strings.Contains(stderr.String(), "서명이 없습니다") {
		t.Fatalf("got %v (stderr %q)", err, stderr.String())
	}
}
