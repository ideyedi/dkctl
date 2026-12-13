// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"io"
	"os"
	"os/exec"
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
	err := verifySignature(t.Context(), gitBin, repo, signed, t.TempDir(), &stderr)
	if ExitCodeOf(err) != ExitSignature || err.Error() != "표준 설정 서명 검증 실패: 커밋 "+signed {
		t.Fatalf("PGP-signed commit: got %v (stderr %q)", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "SSH 서명이 아닙니다") {
		t.Errorf("stderr: %q", stderr.String())
	}
}

// sshSignedRepo returns a fixture repository whose HEAD is SSH-signed with
// a fresh key, plus the allowed_signers line of that key.
func sshSignedRepo(t *testing.T) (repo, signer string) {
	t.Helper()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed")
	}
	repo = newFixtureRepo(t)
	key := filepath.Join(t.TempDir(), "key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "dkctl-test", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	gitT(t, repo, "-c", "gpg.format=ssh", "-c", "user.signingkey="+key, "-c", "commit.gpgsign=true", "commit", "--quiet", "--amend", "--no-edit")
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	return repo, "owner namespaces=\"git\" " + strings.TrimSpace(string(pub)) + "\n"
}

// TestVerifySignaturePinsSSHProgram checks that gpg.ssh.program (and the
// revocation file and trust level) come from dkctl, not from the user's
// git config or GIT_CONFIG_* variables: a fake verifier that vouches for
// any key must not make an unknown signer pass, and a signing-only helper
// configured by the user (1Password's op-ssh-sign) must not make a good
// signature fail.
func TestVerifySignaturePinsSSHProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake ssh-keygen is a shell script")
	}
	gitBin := requireGitT(t)
	newHome(t)
	repo, signer := sshSignedRepo(t)
	head := gitT(t, repo, "rev-parse", "HEAD")

	fake := filepath.Join(t.TempDir(), "fake-keygen")
	script := "#!/bin/sh\ncat >/dev/null\ncase \" $* \" in *find-principals*) echo owner;; *) echo 'Good \"git\" signature for owner with ED25519 key SHA256:fake';; esac\nexit 0\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil { //nolint:gosec // G306: test helper must be executable
		t.Fatal(err)
	}
	broken := filepath.Join(t.TempDir(), "signing-only")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\necho 'only signing is supported' >&2\nexit 1\n"), 0o700); err != nil { //nolint:gosec // G306: test helper must be executable
		t.Fatal(err)
	}
	other := "owner namespaces=\"git\" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\n"
	emptyKRL := filepath.Join(t.TempDir(), "missing-krl")

	// The key is not allowed; the user's config and environment name a
	// verifier that accepts anything.
	isolateGitConfig(t, "[gpg \"ssh\"]\n\tprogram = "+fake+"\n\trevocationFile = "+emptyKRL+"\n[gpg]\n\tminTrustLevel = undefined\n")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "gpg.ssh.program")
	t.Setenv("GIT_CONFIG_VALUE_0", fake)
	t.Setenv("GIT_CONFIG_PARAMETERS", "'gpg.ssh.program'='"+fake+"'")
	setAllowedSigners(t, []byte(other))
	var stderr strings.Builder
	err := verifySignature(t.Context(), gitBin, repo, head, t.TempDir(), &stderr)
	if ExitCodeOf(err) != ExitSignature {
		t.Fatalf("unknown signer with a fake gpg.ssh.program: got %v (stderr %q)", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "허용 목록(allowed_signers)에 없습니다") {
		t.Errorf("stderr: %q", stderr.String())
	}

	// The key is allowed; the user's gpg.ssh.program cannot verify.
	isolateGitConfig(t, "[gpg \"ssh\"]\n\tprogram = "+broken+"\n[gpg]\n\tminTrustLevel = ultimate\n")
	t.Setenv("GIT_CONFIG_VALUE_0", broken)
	t.Setenv("GIT_CONFIG_PARAMETERS", "'gpg.ssh.program'='"+broken+"'")
	setAllowedSigners(t, []byte(signer))
	stderr.Reset()
	if err := verifySignature(t.Context(), gitBin, repo, head, t.TempDir(), &stderr); err != nil {
		t.Fatalf("allowed signer with a signing-only gpg.ssh.program: %v (stderr %q)", err, stderr.String())
	}

	// No ssh-keygen: a clear error instead of git's.
	prev := lookSSHKeygen
	lookSSHKeygen = func(string) (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(func() { lookSSHKeygen = prev })
	err = verifySignature(t.Context(), gitBin, repo, head, t.TempDir(), io.Discard)
	if ExitCodeOf(err) != ExitGeneric || !strings.Contains(err.Error(), "ssh-keygen") {
		t.Errorf("no ssh-keygen: %v", err)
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
	err := verifySignature(t.Context(), gitBin, repo, head, t.TempDir(), &stderr)
	if ExitCodeOf(err) != ExitSignature || !strings.Contains(stderr.String(), "서명이 없습니다") {
		t.Fatalf("got %v (stderr %q)", err, stderr.String())
	}
}

func TestPrintVerifyFailure(t *testing.T) {
	var b strings.Builder
	printVerifyFailure(&b, "Good \"git\" signature with ED25519 key SHA256:aEvbQ0x+Ab/9=\nNo principal matched.\n")
	if got := b.String(); got != "서명 키(SHA256:aEvbQ0x+Ab/9=)가 이 dkctl 빌드의 허용 목록(allowed_signers)에 없습니다.\n" {
		t.Errorf("no principal: %q", got)
	}
	b.Reset()
	printVerifyFailure(&b, "error: bad signature\nfatal: x\n")
	if got := b.String(); got != "git: error: bad signature\ngit: fatal: x\n" {
		t.Errorf("other: %q", got)
	}
}
