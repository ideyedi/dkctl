// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/internal/buildinfo"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

func TestGitArgv(t *testing.T) {
	got := gitArgv(gitCall{Args: []string{"clone", "--depth", "1"}, Pos: []string{"-evil", "dir"}}, "linux")
	want := []string{"-c", "core.autocrlf=false", "-c", "protocol.ext.allow=never", "clone", "--depth", "1", "--", "-evil", "dir"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("linux: %q", got)
	}
	got = gitArgv(gitCall{Config: []string{"gpg.format=ssh"}, Args: []string{"checkout", "--detach"}, Pos: []string{"abc"}, EndOfOptions: true}, "windows")
	want = []string{"-c", "core.autocrlf=false", "-c", "protocol.ext.allow=never", "-c", "core.longpaths=true", "-c", "gpg.format=ssh", "checkout", "--detach", "--end-of-options", "abc"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("windows: %q", got)
	}
	got = gitArgv(gitCall{Args: []string{"rev-parse", "--verify", "HEAD"}}, "darwin")
	if got[len(got)-1] != "HEAD" || strings.Contains(strings.Join(got, " "), " -- ") {
		t.Errorf("no positional: %q", got)
	}
}

func TestGitEnv(t *testing.T) {
	ni := strings.Join(gitEnv(false), " ")
	for _, want := range []string{"GIT_ALLOW_PROTOCOL=https:ssh:file", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never"} {
		if !strings.Contains(ni, want) {
			t.Errorf("non-interactive env lacks %s: %s", want, ni)
		}
	}
	in := strings.Join(gitEnv(true), " ")
	if strings.Contains(in, "GIT_TERMINAL_PROMPT") || strings.Contains(in, "GCM_INTERACTIVE") {
		t.Errorf("interactive env must keep prompts: %s", in)
	}
}

func TestGitBaseEnvStripsRepositoryVars(t *testing.T) {
	in := []string{
		"PATH=/usr/bin", "HOME=/h", "GIT_SSH_COMMAND=ssh -i k", "GIT_CONFIG_GLOBAL=/h/.gitconfig",
		"GIT_DIR=/other/.git", "GIT_WORK_TREE=/other", "GIT_INDEX_FILE=/other/.git/index",
		"GIT_OBJECT_DIRECTORY=/o", "GIT_ALTERNATE_OBJECT_DIRECTORIES=/a", "GIT_COMMON_DIR=/c",
		"GIT_NAMESPACE=n", "GIT_PREFIX=p/", "GIT_CEILING_DIRECTORIES=/", "GIT_DISCOVERY_ACROSS_FILESYSTEM=1",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=x",
		"git_dir=/win/.git",
	}
	got := gitBaseEnv(in)
	want := []string{"PATH=/usr/bin", "HOME=/h", "GIT_SSH_COMMAND=ssh -i k", "GIT_CONFIG_GLOBAL=/h/.gitconfig",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=x"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("gitBaseEnv = %q, want %q", got, want)
	}
}

func TestGitCmdIgnoresInheritedGitDir(t *testing.T) {
	gitBin, err := lookGit()
	if err != nil {
		t.Skip("git not installed")
	}
	other := t.TempDir()
	gitT(t, other, "init", "--quiet")
	gitT(t, other, "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", "other")
	repo := t.TempDir()
	gitT(t, repo, "init", "--quiet")
	gitT(t, repo, "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", "mine")
	want := gitT(t, repo, "rev-parse", "HEAD")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	got, err := runGit(t.Context(), gitBin, gitCall{Dir: repo, Args: []string{"rev-parse", "--verify", "HEAD"}})
	if err != nil || got != want {
		t.Errorf("rev-parse in %s = %q, %v; want %q", repo, got, err, want)
	}
}

func TestClassifyGit(t *testing.T) {
	cases := []struct {
		stderr string
		to     bool
		want   failureKind
	}{
		{"fatal: unable to access 'https://h/r.git/': Could not resolve host: h", false, failNetwork},
		{"fatal: unable to access 'https://h/r.git/': Failed to connect to h port 443 after 3 ms: Couldn't connect to server", false, failNetwork},
		{"ssh: connect to host h port 22: Connection refused\nfatal: Could not read from remote repository.", false, failNetwork},
		{"ssh: Could not resolve hostname h: nodename nor servname provided, or not known", false, failNetwork},
		{"", true, failNetwork},
		{"fatal: Authentication failed for 'https://h/r.git/'", false, failAuth},
		{"fatal: could not read Username for 'https://h': terminal prompts disabled", false, failAuth},
		{"git@h: Permission denied (publickey).\nfatal: Could not read from remote repository.", false, failAuth},
		{"remote: Repository not found.\nfatal: repository 'https://h/r.git/' not found", false, failAuth},
		{"fatal: unable to access 'https://h/r.git/': The requested URL returned error: 403", false, failAuth},
		{"warning: Could not find remote branch nope to clone.\nfatal: Remote branch nope not found in upstream origin", false, failRef},
		{"fatal: couldn't find remote ref refs/heads/nope", false, failRef},
		{"error: Server does not allow request for unadvertised object 0123", false, failRef},
		{"fatal: reference is not a tree: 0123", false, failRef},
		{"fatal: unable to read tree (1111111111111111111111111111111111111111)", false, failRef},
		{"error: pathspec '0123' did not match any file(s) known to git", false, failRef},
		{"fatal: unable to access 'https://h/r.git/': SSL certificate problem: self signed certificate", false, failTLS},
		{"fatal: unable to access 'https://h/r.git/': server certificate verification failed. CAfile: none CRLfile: none", false, failTLS},
		{"fatal: unable to access 'https://h/r.git/': SSL certificate problem: unable to get local issuer certificate", false, failTLS},
		{"fatal: unable to access 'https://h/r.git/': The requested URL returned error: 500", false, failServer},
		{"fatal: unable to access 'https://h/r.git/': The requested URL returned error: 503", false, failServer},
		{"fatal: '/nope' does not appear to be a git repository", false, failOther},
		{"something unexpected", false, failOther},
	}
	for _, c := range cases {
		if got := classifyGit(c.stderr, c.to); got != c.want {
			t.Errorf("classifyGit(%q, %v) = %v, want %v", c.stderr, c.to, got, c.want)
		}
	}
}

func TestGitFailureMessages(t *testing.T) {
	repo := "https://user:secret@host.example/r.git?x=1"
	pinned := Source{RepoFrom: OriginConfig, RefFrom: OriginConfig}
	cases := []struct {
		stderr  string
		src     Source
		code    int
		msg     string
		printed bool // git's stderr is printed before the error
	}{
		{"fatal: unable to access 'https://user:secret@host.example/r.git/': Could not resolve host: host.example", Source{}, ExitNetwork, "표준 설정 저장소에 연결할 수 없습니다(https://***@host.example/r.git). 네트워크/VPN을 확인하세요.", true},
		{"fatal: Authentication failed", Source{}, ExitAuth, "표준 설정 저장소 인증에 실패했습니다. git 자격증명을 확인하세요.", true},
		{"fatal: Remote branch v9 not found in upstream origin", Source{}, ExitRefMissing, "ref 'v9'를 찾을 수 없습니다.", true},
		{"fatal: Remote branch v9 not found in upstream origin", pinned, ExitRefMissing, "ref 'v9'를 찾을 수 없습니다. config.yaml에 고정된 ref입니다. --ref로 다른 ref를 지정하거나 'dkctl config sync --unpin'으로 고정을 해제하세요.", true},
		{"fatal: unable to access 'https://host.example/r.git/': Could not resolve host: host.example", pinned, ExitNetwork, "표준 설정 저장소에 연결할 수 없습니다(https://***@host.example/r.git). 네트워크/VPN을 확인하세요. config.yaml에 고정된 repo입니다. --repo로 다른 저장소를 지정하거나 'dkctl config sync --unpin'으로 고정을 해제하세요.", true},
		{"fatal: unable to access 'https://host.example/r.git/': SSL certificate problem: self signed certificate", Source{}, ExitGeneric, "표준 설정 저장소(https://***@host.example/r.git)의 서버 인증서를 확인할 수 없습니다. 사내 프록시나 자체 CA를 쓴다면 git의 http.sslCAInfo를 설정하세요.", true},
		{"fatal: unable to access 'https://host.example/r.git/': The requested URL returned error: 502", Source{}, ExitGeneric, "표준 설정 저장소 서버 오류입니다(https://***@host.example/r.git). 잠시 후 다시 실행하세요.", true},
		// Unclassified: the distinct fatal lines are embedded (the cause
		// first, not only git's generic trailer), nothing printed.
		{"Cloning into '/x/.staging-1'...\nfatal: '/nope' does not appear to be a git repository\nfatal: Could not read from remote repository.\n\nPlease make sure you have the correct access rights\nand the repository exists.", Source{}, ExitGeneric, "표준 설정 저장소를 받지 못했습니다(https://***@host.example/r.git): fatal: '/nope' does not appear to be a git repository; fatal: Could not read from remote repository.", false},
		// Repeated lines once, at most three.
		{"error: a\nerror: a\nfatal: b\nerror: c\nfatal: d", Source{}, ExitGeneric, "표준 설정 저장소를 받지 못했습니다(https://***@host.example/r.git): error: a; fatal: b; error: c", false},
		// No stderr (broken git binary): the exit status is the reason.
		{"", Source{}, ExitGeneric, "표준 설정 저장소를 받지 못했습니다(https://***@host.example/r.git): exit status 128", false},
	}
	for _, c := range cases {
		var buf strings.Builder
		err := gitFailure(&gitError{Args: []string{"clone"}, Stderr: c.stderr, Err: errors.New("exit status 128")}, fetchTarget{Repo: repo, Ref: "v9", Src: c.src}, &buf)
		if ExitCodeOf(err) != c.code || err.Error() != c.msg {
			t.Errorf("got %d %q, want %d %q", ExitCodeOf(err), err.Error(), c.code, c.msg)
		}
		if got := buf.Len() > 0; got != c.printed {
			t.Errorf("%q: printed %v (%q), want %v", c.stderr, got, buf.String(), c.printed)
		}
		if strings.Contains(buf.String(), "secret") || strings.Contains(err.Error(), "secret") {
			t.Errorf("secret leaked: %q / %q", buf.String(), err.Error())
		}
	}
	var buf strings.Builder
	err := gitFailure(&gitError{Args: []string{"clone"}, Canceled: true, Err: errors.New("signal: killed")}, fetchTarget{Repo: repo}, &buf)
	if ExitCodeOf(err) != ExitGeneric || err.Error() != "표준 설정 동기화가 중단되었습니다." || buf.Len() != 0 {
		t.Errorf("canceled: %v %q", err, buf.String())
	}
}

func TestGitErrorWithoutStderr(t *testing.T) {
	e := &gitError{Args: []string{"version"}, Err: errors.New("exit status 127")}
	if got := e.Error(); got != "git version: exit status 127" {
		t.Errorf("got %q", got)
	}
}

func TestParseGitVersion(t *testing.T) {
	cases := map[string][3]int{
		"git version 2.54.0 (Apple Git-157)": {2, 54, 0},
		"git version 2.45.1.windows.1":       {2, 45, 1},
		"git version 2.34":                   {2, 34, 0},
	}
	for in, want := range cases {
		got, ok := parseGitVersion(in)
		if !ok || got != want {
			t.Errorf("%q: %v %v", in, got, ok)
		}
	}
	if v, _ := parseGitVersion("git version 2.33.9"); !versionLess(v, minSigningGit) {
		t.Error("2.33.9 must be < 2.34")
	}
	if v, _ := parseGitVersion("git version 2.34.0"); versionLess(v, minSigningGit) {
		t.Error("2.34.0 must be accepted")
	}
}

func TestCheckRef(t *testing.T) {
	sha1 := strings.Repeat("a", 40)
	sha256 := strings.Repeat("b", 64)
	if k, err := CheckRef(sha1); err != nil || k != RefSHA {
		t.Errorf("40 hex: %v %v", k, err)
	}
	if k, err := CheckRef(sha256); err != nil || k != RefSHA {
		t.Errorf("64 hex: %v %v", k, err)
	}
	for _, short := range []string{"abc1234", strings.Repeat("c", 39), "deadbeef"} {
		_, err := CheckRef(short)
		if ExitCodeOf(err) != ExitGeneric || err.Error() != "전체 커밋 SHA(40자리 또는 64자리)를 지정하세요." {
			t.Errorf("%s: %v", short, err)
		}
	}
	upper := "17055BE7D043" + strings.Repeat("a", 28)
	if _, err := CheckRef(upper); ExitCodeOf(err) != ExitGeneric || err.Error() != "커밋 SHA는 소문자로 지정하세요: "+strings.ToLower(upper) {
		t.Errorf("upper-case SHA: %v", err)
	}
	if _, err := CheckRef("--upload-pack=x"); ExitCodeOf(err) != ExitGeneric {
		t.Errorf("leading dash: %v", err)
	}
	for _, ok := range []string{"stable", "v1.2.3", "main", "abc123", strings.Repeat("a", 41), "ABCDEF1"} {
		if k, err := CheckRef(ok); err != nil || k != RefName {
			t.Errorf("%s: %v %v", ok, k, err)
		}
	}
	if err := CheckRepo("-oProxyCommand=x"); ExitCodeOf(err) != ExitGeneric {
		t.Errorf("repo leading dash: %v", err)
	}
	for _, bad := range []string{"http://host.example/r.git", "git://host.example/r.git", "ext::sh -c x", "foo://x"} {
		err := CheckRepo(bad)
		if bad == "ext::sh -c x" {
			// scp-like to git ("ext" host); git itself refuses the ext
			// transport (protocol.ext.allow=never).
			continue
		}
		if ExitCodeOf(err) != ExitGeneric || err == nil || !strings.Contains(err.Error(), "지원하는 형식: https://, ssh://, file://") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	for _, good := range []string{"https://h/r.git", "ssh://git@h/r.git", "file:///tmp/r", "git@h:r.git", "/tmp/r", "./r", "HTTPS://h/r.git"} {
		if err := CheckRepo(good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	if err := CheckRepo(""); ExitCodeOf(err) != ExitNoRepo || err.Error() != "표준 설정 저장소가 지정되지 않았습니다. --repo를 지정하세요." {
		t.Errorf("empty repo: %v", err)
	}
}

func TestResolveSource(t *testing.T) {
	uc := userconfig.New()
	repo, ref, err := ResolveSource(uc, "", "", false)
	if err != nil || repo != buildinfo.ConfigRepoURL || ref != buildinfo.DefaultConfigRef {
		t.Errorf("defaults: %s %s %v", repo, ref, err)
	}
	uc.Standard.Repo, uc.Standard.Ref = "file:///pinned", "v1"
	if repo, ref, _ = ResolveSource(uc, "", "", false); repo != "file:///pinned" || ref != "v1" {
		t.Errorf("config: %s %s", repo, ref)
	}
	if repo, ref, _ = ResolveSource(uc, "file:///flag", "v2", false); repo != "file:///flag" || ref != "v2" {
		t.Errorf("flags: %s %s", repo, ref)
	}
	if repo, ref, _ = ResolveSource(uc, "", "", true); repo != buildinfo.ConfigRepoURL || ref != buildinfo.DefaultConfigRef {
		t.Errorf("unpin: %s %s", repo, ref)
	}
	if _, _, err = ResolveSource(uc, "x", "", true); ExitCodeOf(err) != ExitGeneric {
		t.Errorf("unpin+repo: %v", err)
	}
	s, _ := ResolveSourceInfo(uc, "file:///flag", "", false)
	if s.RepoFrom != OriginFlag || s.RefFrom != OriginConfig || s.Ref != "v1" {
		t.Errorf("origins: %+v", s)
	}
	if s, _ = ResolveSourceInfo(userconfig.New(), "", "", false); s.RepoFrom != OriginDefault || s.RefFrom != OriginDefault {
		t.Errorf("default origins: %+v", s)
	}
	if s, _ = ResolveSourceInfo(uc, "", "", true); s.RepoFrom != OriginDefault || s.RefFrom != OriginDefault {
		t.Errorf("unpin origins: %+v", s)
	}
}

func TestResolveRepo(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	bundle := filepath.Join(h, "bundle")
	writeFile(t, filepath.Join(bundle, ".git", "HEAD"), "ref: refs/heads/stable\n")
	for _, in := range []string{"~/bundle", bundle} {
		got, local, err := resolveRepo(in)
		if err != nil || !local || got != bundle {
			t.Errorf("%s: %q %v %v", in, got, local, err)
		}
	}
	// A bare repository and a git bundle file are accepted too.
	bare := filepath.Join(h, "bare.git")
	writeFile(t, filepath.Join(bare, "HEAD"), "ref: refs/heads/stable\n")
	writeFile(t, filepath.Join(bare, "objects", "info", "x"), "")
	writeFile(t, filepath.Join(bare, "refs", "heads", "x"), "")
	bundleFile := filepath.Join(h, "std.bundle")
	writeFile(t, bundleFile, "# v2 git bundle\n")
	for _, in := range []string{bare, bundleFile} {
		if got, local, err := resolveRepo(in); err != nil || !local || got != in {
			t.Errorf("%s: %q %v %v", in, got, local, err)
		}
	}
	// A directory without git data (a "Download ZIP" copy) is not a
	// repository, whatever git would say ("does not exist").
	plain := filepath.Join(h, "plain")
	writeFile(t, filepath.Join(plain, "clusters.yaml"), "x")
	_, local, err := resolveRepo(plain)
	if !local || ExitCodeOf(err) != ExitGeneric || err.Error() != "git 저장소가 아닙니다: "+plain+". 저장소를 git clone으로 복사한 사본을 지정하세요(zip으로 받은 파일에는 커밋과 서명 정보가 없어 쓸 수 없습니다)." {
		t.Errorf("plain dir: %v %v", local, err)
	}
	_, local, err = resolveRepo("~/missing")
	if !local || ExitCodeOf(err) != ExitGeneric || err.Error() != "로컬 저장소 경로를 찾을 수 없습니다: "+filepath.Join(h, "missing") {
		t.Errorf("missing: %v %v", local, err)
	}
	for _, remote := range []string{"https://h/r.git", "git@h:r.git", "h:r"} {
		if got, local, err := resolveRepo(remote); err != nil || local || got != remote {
			t.Errorf("%s: %q %v %v", remote, got, local, err)
		}
	}
}
