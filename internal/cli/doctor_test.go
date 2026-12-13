// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/awsprof"
	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubeconfig"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

// testDoctorEnv is a doctorEnv that runs no external program and isolates
// the AWS files.
func testDoctorEnv(t *testing.T, p home.Paths, goos string, env map[string]string) doctorEnv {
	t.Helper()
	aws := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(aws, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(aws, "credentials"))
	return doctorEnv{
		p:        p,
		goos:     goos,
		getenv:   func(k string) string { return env[k] },
		lookPath: func(string) (string, error) { return "", errors.New("not found") },
		exe:      func() (string, error) { return "", errors.New("no exe") },
		now:      time.Now(),
	}
}

// isolateHomes points every home at fresh temp dirs, clears the dkctl and
// kubectl variables of the developer's environment that change what the
// commands do, and returns the dkctl home.
func isolateHomes(t *testing.T) string {
	t.Helper()
	uh := t.TempDir()
	t.Setenv("HOME", uh)
	t.Setenv("USERPROFILE", uh)
	t.Setenv("KUBECONFIG", "")
	for _, k := range devEnvVars {
		t.Setenv(k, "")
	}
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(uh, "aws-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(uh, "aws-credentials"))
	h := filepath.Join(uh, "dkctl-home")
	t.Setenv("DKCTL_HOME", h)
	return h
}

// Recovery notices of an interrupted sync reach stderr under doctor
// (6.2.6), and the stdout report stays free of them.
func TestDoctorReportsRecoveryOnStderr(t *testing.T) {
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	old := filepath.Join(p.StandardDir(), ".old-100")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	out, errOut, _ := run(t, "doctor")
	if !strings.Contains(errOut, "중단된 sync를 복구했습니다") {
		t.Fatalf("recovery notice missing from stderr:\n%s", errOut)
	}
	if strings.Contains(out, "중단된 sync를 복구했습니다") {
		t.Fatalf("recovery notice on stdout:\n%s", out)
	}
	if _, err := os.Stat(p.StandardCurrent()); err != nil {
		t.Fatalf("recovery did not run: %v", err)
	}
}

// An interactive command (`dkctl config status`) warns about a stale
// kubeconfig exec path (6.1.3).
func TestConfigStatusWarnsCommandPathMismatch(t *testing.T) {
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	data, err := os.ReadFile(filepath.Join("..", "..", "test", "testdata", "kubeconfig", "dkctl-sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Kubeconfig(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "dkctl-new")
	orig := kubeconfig.ExecutableFunc
	kubeconfig.ExecutableFunc = func() (string, error) { return exe, nil }
	t.Cleanup(func() { kubeconfig.ExecutableFunc = orig })

	_, errOut, _ := run(t, "config", "status")
	if !strings.Contains(errOut, kubeconfig.CommandPathWarning("dkctl", exe)) {
		t.Fatalf("command-path warning missing:\n%s", errOut)
	}
}

// Check 11 prints the dkctl home actually in use and the AWS SDK files.
func TestDoctorHomeCheckPrintsResolvedPaths(t *testing.T) {
	isolateHomes(t)
	p := home.Paths{Root: filepath.Join(t.TempDir(), "custom-dkctl")}
	e := testDoctorEnv(t, p, "windows", map[string]string{"HOME": `/c/msys/home/u`, "USERPROFILE": `C:\Users\u`})
	awsCfg := filepath.Join(t.TempDir(), "aws-config")
	awsCreds := filepath.Join(t.TempDir(), "aws-credentials")
	t.Setenv("AWS_CONFIG_FILE", awsCfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", awsCreds)
	var msg string
	for _, r := range runDoctor(&cobra.Command{}, e) {
		if r.Name == "홈 디렉터리" {
			msg = r.Msg
		}
	}
	if msg == "" {
		t.Fatal("home check missing")
	}
	for _, want := range []string{"dkctl 홈 " + p.Root, "kubeconfig 기본 " + filepath.Join(home.UserHome(), ".kube", "config"), "AWS config " + awsCfg, "AWS credentials " + awsCreds} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message %q lacks %q", msg, want)
		}
	}
}

// findRows returns the doctor rows named name.
func findRows(results []checkResult, name string) []checkResult {
	var out []checkResult
	for _, r := range results {
		if r.Name == name {
			out = append(out, r)
		}
	}
	return out
}

// An unparseable dkctl kubeconfig is a FAIL with a recovery that works
// (apply cannot repair the file in place).
func TestDoctorUnparseableDkctlKubeconfig(t *testing.T) {
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Kubeconfig(), []byte("clusters: [unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rows := findRows(runDoctor(&cobra.Command{}, testDoctorEnv(t, p, "linux", nil)), "kubeconfig exec 경로")
	// The fix is kubeconfig.RecoveryHint (in words, quoted paths), not a
	// shell command.
	if len(rows) != 1 || rows[0].Level != levelFail || !strings.HasPrefix(rows[0].Msg, "dkctl kubeconfig를 해석할 수 없습니다: ") ||
		rows[0].Fix != kubeconfig.RecoveryHint(p.Kubeconfig()) || strings.Contains(rows[0].Fix, "'mv ") {
		t.Fatalf("rows %+v", rows)
	}

	// A read error is no parse error: moving the file aside is no fix.
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	if err := os.Chmod(p.Kubeconfig(), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p.Kubeconfig(), 0o600) })
	rows = findRows(runDoctor(&cobra.Command{}, testDoctorEnv(t, p, "linux", nil)), "kubeconfig exec 경로")
	if len(rows) != 1 || rows[0].Level != levelFail || !strings.HasPrefix(rows[0].Msg, "dkctl kubeconfig를 읽을 수 없습니다: ") ||
		strings.Contains(rows[0].Fix, ".broken") || !strings.Contains(rows[0].Fix, "권한") {
		t.Fatalf("unreadable: %+v", rows)
	}
}

// The exec-path mismatch is reported in row 5 and, like every interactive
// command (spec 6.1.3), once on stderr; the row has no particle after the
// inserted path.
func TestDoctorReportsCommandPathMismatchOnce(t *testing.T) {
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	data, err := os.ReadFile(filepath.Join("..", "..", "test", "testdata", "kubeconfig", "dkctl-sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Kubeconfig(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "dkctl-new")
	orig := kubeconfig.ExecutableFunc
	kubeconfig.ExecutableFunc = func() (string, error) { return exe, nil }
	t.Cleanup(func() { kubeconfig.ExecutableFunc = orig })

	out, errOut, _ := run(t, "doctor")
	if want := kubeconfig.CommandPathWarning("dkctl", exe) + "\n"; strings.Count(errOut, want) != 1 || strings.Count(errOut, "실행 파일 경로") != 1 {
		t.Fatalf("want the stderr warning once:\n%s", errOut)
	}
	if strings.Contains(out, "실행 파일 경로가") {
		t.Fatalf("stderr warning on stdout:\n%s", out)
	}
	if !strings.Contains(out, "[WARN] kubeconfig exec 경로: kubeconfig의 실행 파일: dkctl, 현재 실행 파일: "+exe+"\n") {
		t.Fatalf("row missing:\n%s", out)
	}
}

// Nested prefixes are gone from the rw current-context row, its hint names
// the cluster, and the 6.1.7 notice goes to stderr verbatim.
func TestDoctorRWContextRowHasNoNestedPrefix(t *testing.T) {
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	data, err := os.ReadFile(filepath.Join("..", "..", "test", "testdata", "kubeconfig", "dkctl-sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "current-context: demo-ro", "current-context: demo-rw", 1))
	if err := os.WriteFile(p.Kubeconfig(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	e := testDoctorEnv(t, p, "linux", nil)
	var stderr bytes.Buffer
	e.stderr = &stderr
	rows := findRows(runDoctor(&cobra.Command{}, e), "current-context")
	if len(rows) != 1 || rows[0].Level != levelWarn || rows[0].Msg != "쓰기 권한 컨텍스트 유지 중: demo-rw" ||
		rows[0].Fix != "읽기전용으로 돌아가려면 'dkctl use demo'" {
		t.Fatalf("rows %+v", rows)
	}
	if got := stderr.String(); got != "[주의] 쓰기 권한 컨텍스트 유지 중: demo-rw\n" {
		t.Fatalf("stderr %q", got)
	}
	out, errOut, _ := run(t, "doctor")
	if !strings.Contains(errOut, "[주의] 쓰기 권한 컨텍스트 유지 중: demo-rw\n") || strings.Contains(out, "[주의]") ||
		!strings.Contains(out, "[WARN] current-context: 쓰기 권한 컨텍스트 유지 중: demo-rw\n") {
		t.Fatalf("out:\n%s\nerr:\n%s", out, errOut)
	}
}

func TestRWCluster(t *testing.T) {
	for _, tc := range []struct {
		a    kubeconfig.Active
		want string
	}{
		{kubeconfig.Active{Context: "alpha-rw", User: "dkctl-alpha-rw"}, "alpha"},
		{kubeconfig.Active{Context: "renamed", User: "dkctl-my-cluster-rw"}, "my-cluster"},
		{kubeconfig.Active{Context: "beta-rw", User: "other"}, "beta"},
	} {
		if got := rwCluster(tc.a); got != tc.want {
			t.Errorf("%+v: got %q, want %q", tc.a, got, tc.want)
		}
	}
}

// Doctor rows do not repeat themselves in their hints or prefixes.
func TestDoctorHintTexts(t *testing.T) {
	// aws CLI: the row says it is missing; the hint only says how to fix.
	if strings.Contains(awsCLIInstallFix, "찾을 수 없습니다") || !strings.Contains(awsCLIInstallFix, "https://") {
		t.Errorf("aws CLI fix %q", awsCLIInstallFix)
	}
	// Unusable profile: no "AWS 프로필 '<name>'" after the name.
	nf := (&awsprof.ProfileNotFoundError{Profile: "nosuch", Source: "dkctl-alpha-rw"}).Error()
	if got := profileProblem("dkctl-alpha-rw", nf); got != "dkctl-alpha-rw의 source_profile이 없습니다: nosuch" {
		t.Errorf("profileProblem %q", got)
	}
	// A cause on another profile of the chain keeps its name.
	other := (&awsprof.ProfileNotFoundError{Profile: "nosuch", Source: "base"}).Error()
	if got := profileProblem("dkctl-alpha-rw", other); got != "dkctl-alpha-rw: "+other {
		t.Errorf("profileProblem chain %q", got)
	}
	// ro == rw: the fix line names config.yaml; the message does not.
	msg, same := userconfig.SameProfileWarning("alpha", catalog.ResolvedProfiles{RO: "p", RW: "p"})
	if !same {
		t.Fatal("not same")
	}
	if got := sameProfileMsg(msg); strings.Contains(got, "config.yaml") || strings.HasPrefix(got, "경고") || !strings.Contains(got, "클러스터 alpha의 ro와 rw가 같은 AWS 프로필(p)") {
		t.Errorf("sameProfileMsg %q", got)
	}
}

// A leftover kubeconfig.lock older than a few minutes is reported.
func TestDoctorStaleKubeconfigLock(t *testing.T) {
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	lockPath := p.Kubeconfig() + ".lock"
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e := testDoctorEnv(t, p, "linux", nil)
	if rows := findRows(runDoctor(&cobra.Command{}, e), "kubeconfig 잠금"); len(rows) != 0 {
		t.Fatalf("fresh lock reported: %+v", rows)
	}
	old := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}
	rows := findRows(runDoctor(&cobra.Command{}, e), "kubeconfig 잠금")
	if len(rows) != 1 || rows[0].Level != levelWarn || !strings.Contains(rows[0].Fix, "rm "+lockPath) {
		t.Fatalf("rows %+v", rows)
	}
}

// An unreadable user kubeconfig breaks every dkctl kubectl/tui call.
func TestDoctorUnreadableUserKubeconfig(t *testing.T) {
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	bad := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(bad, []byte("contexts: [unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", bad)
	rows := findRows(runDoctor(&cobra.Command{}, testDoctorEnv(t, p, "linux", nil)), "사용자 kubeconfig")
	if len(rows) != 1 || rows[0].Level != levelFail || !strings.Contains(rows[0].Fix, "DKCTL_KUBECONFIG_MODE=passthrough") {
		t.Fatalf("rows %+v", rows)
	}
}

func TestIgnoredOverrides(t *testing.T) {
	cc := &catalog.ClusterCatalog{Clusters: []catalog.Cluster{
		{Name: "alpha", Access: catalog.Access{RO: &catalog.ProfileRef{AWSProfile: "a-ro"}, RW: &catalog.ProfileRef{AWSProfile: "a-rw"}}},
		{Name: "beta", Access: catalog.Access{RO: &catalog.ProfileRef{AWSProfile: "b-ro"}}},
	}}
	uc := userconfig.New()
	if rows := ignoredOverrides(cc, uc, "cfg"); len(rows) != 0 {
		t.Fatalf("no overrides: %+v", rows)
	}
	uc.Profiles = map[string]userconfig.ProfileOverride{
		"alpha": {RO: "x", RW: "y"},
		"alpah": {RO: "x"},
		"beta":  {RW: "z"},
	}
	rows := ignoredOverrides(cc, uc, "cfg")
	if len(rows) != 2 {
		t.Fatalf("rows %+v", rows)
	}
	if rows[0].Level != levelWarn || rows[0].Msg != `카탈로그에 없는 클러스터: "alpah" (사용 가능: alpha, beta)` {
		t.Errorf("unknown row %+v", rows[0])
	}
	if !strings.Contains(rows[1].Msg, `"beta"`) || strings.Contains(rows[1].Msg, "alpha") {
		t.Errorf("rw row %+v", rows[1])
	}
}

// Group/other readable home or cache and writable entries in
// standard/current are WARNs (5.5.1 wants 0700/0600).
func TestDoctorLoosePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	h := isolateHomes(t)
	p := home.Paths{Root: h}
	if err := os.MkdirAll(p.StandardCurrent(), 0o700); err != nil {
		t.Fatal(err)
	}
	e := testDoctorEnv(t, p, "linux", nil)
	rows := findRows(runDoctor(&cobra.Command{}, e), "권한")
	if len(rows) != 1 || rows[0].Level != levelOK {
		t.Fatalf("safe home: %+v", rows)
	}
	if err := os.Mkdir(p.CacheDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p.CacheDir(), 0o750); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(p.StandardCurrent(), "clusters.yaml")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f, 0o666); err != nil {
		t.Fatal(err)
	}
	rows = findRows(runDoctor(&cobra.Command{}, e), "권한")
	if len(rows) != 1 || rows[0].Level != levelWarn ||
		!strings.Contains(rows[0].Msg, p.CacheDir()+"(0750)") || !strings.Contains(rows[0].Msg, f) ||
		!strings.Contains(rows[0].Fix, "chmod 700 "+p.CacheDir()) || !strings.Contains(rows[0].Fix, "chmod -R go-rwx "+p.StandardCurrent()) {
		t.Fatalf("loose: %+v", rows)
	}
	// Group/other writable stays a FAIL.
	if err := os.Chmod(h, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(h, 0o700) })
	rows = findRows(runDoctor(&cobra.Command{}, e), "권한")
	if len(rows) != 2 || rows[0].Level != levelFail || rows[1].Level != levelWarn {
		t.Fatalf("writable: %+v", rows)
	}
}

// doctor runs when the dkctl home is a file or a dangling symlink: check 1
// is a FAIL with a fix and the checks that do not need the home still run.
func TestDoctorHomeNotDirectory(t *testing.T) {
	uh := filepath.Dir(isolateHomes(t))
	file := filepath.Join(uh, "home-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	homes := map[string]string{"file": file}
	if runtime.GOOS != "windows" {
		link := filepath.Join(uh, "home-link")
		if err := os.Symlink(filepath.Join(uh, "missing"), link); err != nil {
			t.Fatal(err)
		}
		homes["dangling symlink"] = link
	}
	for kind, h := range homes {
		for _, viaFlag := range []bool{false, true} {
			args := []string{"doctor"}
			if viaFlag {
				t.Setenv("DKCTL_HOME", "")
				args = []string{"--home", h, "doctor"}
			} else {
				t.Setenv("DKCTL_HOME", h)
			}
			out, errOut, code := run(t, args...)
			want := map[string]string{"file": "[FAIL] dkctl 홈: 디렉터리가 아닌 파일입니다: " + h + "\n",
				"dangling symlink": "[FAIL] dkctl 홈: 없는 경로를 가리키는 심볼릭 링크입니다: " + h + "\n"}[kind]
			if code != 1 || !strings.Contains(out, want) || strings.Count(out, "dkctl 홈") != 1 || strings.Count(out, "[FAIL]") != 1 {
				t.Fatalf("%s (flag %v): code %d stdout %q stderr %q", kind, viaFlag, code, out, errOut)
			}
			// Checks that do not read the home still run; the others are
			// skipped (INFO) instead of failing on the non-directory.
			if !strings.Contains(out, "] git: ") || !strings.Contains(out, "[INFO] 표준 설정: "+msgHomeSkipped+"\n") ||
				!strings.Contains(out, "[INFO] kubectl shim: "+msgHomeSkipped+"\n") {
				t.Fatalf("%s (flag %v): rows:\n%s", kind, viaFlag, out)
			}
			if _, err := os.Lstat(filepath.Join(uh, "missing")); err == nil {
				t.Fatalf("%s: doctor created the symlink target", kind)
			}
		}
	}
	// Other commands still fail on such a home.
	t.Setenv("DKCTL_HOME", "")
	if _, _, code := run(t, "--home", file, "config", "path"); code == 0 {
		t.Fatal("config path accepted a file as home")
	}
}

// doctor reports a home that is unusable for other reasons (a parent is a
// file, no permission, a path list separator) once, as check 1, and skips
// the checks that read the home instead of cascading raw errors.
func TestDoctorHomeUnusable(t *testing.T) {
	uh := filepath.Dir(isolateHomes(t))
	file := filepath.Join(uh, "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	type tc struct {
		home, msg string
		setup     func()
	}
	cases := map[string]tc{
		"parent is a file": {home: filepath.Join(file, "sub"), msg: "상위 경로 중에 디렉터리가 아닌 파일이 있습니다: " + filepath.Join(file, "sub")},
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		locked := filepath.Join(uh, "locked")
		denied := filepath.Join(uh, "ro")
		cases["home mode 000"] = tc{home: locked, msg: "권한이 없어 쓸 수 없습니다: " + locked + "\n", setup: func() {
			if err := os.Mkdir(locked, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(locked, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		}}
		// A home that does not exist: the nearest existing directory above
		// it is blamed, with its mode, and the fix targets it.
		cases["parent not writable"] = tc{home: filepath.Join(denied, "sub"),
			msg: "상위 디렉터리에 권한이 없어 홈을 만들 수 없습니다: " + denied + " (모드 0500, 홈 경로: " + filepath.Join(denied, "sub") + ")\n" +
				"       → 본인 소유인지 확인하고 'chmod u+rwx " + denied + "'로", setup: func() {
				if err := os.Mkdir(denied, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(denied, 0o700) })
			}}
		closed := filepath.Join(uh, "closed")
		cases["ancestor mode 000"] = tc{home: filepath.Join(closed, "a", "h"),
			msg: "상위 디렉터리에 권한이 없어 홈을 만들 수 없습니다: " + closed + " (모드 0000, 홈 경로: " + filepath.Join(closed, "a", "h") + ")\n" +
				"       → 본인 소유인지 확인하고 'chmod u+rwx " + closed + "'로", setup: func() {
				if err := os.Mkdir(closed, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(closed, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
			}}
		cases["list separator"] = tc{home: filepath.Join(uh, "a:b"), msg: "경로에 ':' 문자를 쓸 수 없습니다"}
	}
	for name, c := range cases {
		if c.setup != nil {
			c.setup()
		}
		t.Setenv("DKCTL_HOME", c.home)
		out, errOut, code := run(t, "doctor")
		if code != 1 || !strings.Contains(out, "[FAIL] dkctl 홈: "+c.msg) || strings.Count(out, "[FAIL]") != 1 || strings.Count(out, "dkctl 홈") != 1 {
			t.Fatalf("%s: code %d stdout:\n%s\nstderr: %s", name, code, out, errOut)
		}
		// No raw Go errors, no mv/apply recovery and no OK permissions row.
		for _, bad := range []string{"not a directory", "permission denied", ".broken", "[OK  ] 권한", "[OK  ] dkctl 홈"} {
			if strings.Contains(out+errOut, bad) {
				t.Fatalf("%s: %q in output:\n%s\nstderr: %s", name, bad, out, errOut)
			}
		}
		for _, skipped := range []string{"사용자 설정", "표준 설정", "kubeconfig exec 경로", "kubectl shim"} {
			if !strings.Contains(out, "[INFO] "+skipped+": "+msgHomeSkipped+"\n") {
				t.Fatalf("%s: %s not marked skipped:\n%s", name, skipped, out)
			}
		}
		if !strings.Contains(out, "] git: ") {
			t.Fatalf("%s: git check missing:\n%s", name, out)
		}
	}
}

// writeDkctlKubeconfig writes a dkctl kubeconfig whose exec command is cmd.
func writeDkctlKubeconfig(t *testing.T, p home.Paths, cmd string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "test", "testdata", "kubeconfig", "dkctl-sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.ReplaceAll(string(data), "command: dkctl", "command: "+cmd))
	if err := os.WriteFile(p.Kubeconfig(), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A kuberc credential plugin policy that does not allow the exec command
// recorded in the dkctl kubeconfig is a WARN. Matching follows client-go:
// the recorded path, or an entry whose exec.LookPath equals it; a symlink
// to the same binary does not match.
func TestDoctorKubercAllowlist(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks and executable bits")
	}
	h := isolateHomes(t)
	uh := filepath.Dir(h)
	p := home.Paths{Root: h}
	realDir := filepath.Join(t.TempDir(), "real")
	linkDir := filepath.Join(t.TempDir(), "brew-bin")
	for _, d := range []string{realDir, linkDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(realDir, "dkctl")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	link := filepath.Join(linkDir, "dkctl")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	writeDkctlKubeconfig(t, p, exe)

	kubercAt := func(path, policy string, entries ...string) {
		t.Helper()
		body := "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\n"
		if policy != "" {
			body += "credentialPluginPolicy: " + policy + "\n"
		}
		if len(entries) > 0 {
			body += "credentialPluginAllowlist:\n"
			for _, e := range entries {
				body += "- command: " + e + "\n"
			}
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	defaultKuberc := filepath.Join(uh, ".kube", "kuberc")
	rowsFor := func(env map[string]string) []checkResult {
		t.Helper()
		e := testDoctorEnv(t, p, "linux", env)
		e.lookPath = func(name string) (string, error) {
			if name == "git" || name == "aws" {
				return "", errors.New("not found")
			}
			return exec.LookPath(name)
		}
		return findRows(runDoctor(&cobra.Command{}, e), "kuberc 플러그인 정책")
	}

	// No kuberc, or one without a policy: nothing to report.
	if rows := rowsFor(nil); len(rows) != 0 {
		t.Fatalf("no kuberc: %+v", rows)
	}
	kubercAt(defaultKuberc, "")
	if rows := rowsFor(nil); len(rows) != 0 {
		t.Fatalf("no policy: %+v", rows)
	}
	// The recorded (real) path is allowed.
	kubercAt(defaultKuberc, "Allowlist", "/usr/bin/other", exe)
	if rows := rowsFor(nil); len(rows) != 0 {
		t.Fatalf("real path allowed: %+v", rows)
	}
	// "dkctl" found on PATH at the real path is allowed.
	t.Setenv("PATH", realDir)
	kubercAt(defaultKuberc, "Allowlist", "dkctl")
	if rows := rowsFor(nil); len(rows) != 0 {
		t.Fatalf("PATH real dir: %+v", rows)
	}
	// "dkctl" on PATH through a symlink (Homebrew) is blocked by client-go.
	t.Setenv("PATH", linkDir)
	rows := rowsFor(nil)
	if len(rows) != 1 || rows[0].Level != levelWarn ||
		!strings.HasSuffix(rows[0].Msg, exe+" (심볼릭 링크 경로는 일치로 보지 않습니다: "+link+")") ||
		!strings.Contains(rows[0].Fix, defaultKuberc+"의 credentialPluginAllowlist") || !strings.Contains(rows[0].Fix, "- command: "+exe) {
		t.Fatalf("symlink on PATH: %+v", rows)
	}
	// So is the symlink's absolute path.
	kubercAt(defaultKuberc, "Allowlist", link)
	if rows := rowsFor(nil); len(rows) != 1 || !strings.Contains(rows[0].Msg, link) {
		t.Fatalf("symlink path: %+v", rows)
	}
	// $KUBERC wins over the default file; KUBERC=off disables kuberc.
	custom := filepath.Join(t.TempDir(), "kuberc")
	kubercAt(custom, "DenyAll")
	rows = rowsFor(map[string]string{"KUBERC": custom})
	if len(rows) != 1 || !strings.Contains(rows[0].Msg, "DenyAll") || !strings.Contains(rows[0].Msg, custom) ||
		!strings.Contains(rows[0].Fix, "Allowlist로 바꾸고") || !strings.Contains(rows[0].Fix, "- command: "+exe) {
		t.Fatalf("KUBERC DenyAll: %+v", rows)
	}
	if rows := rowsFor(map[string]string{"KUBERC": "off"}); len(rows) != 0 {
		t.Fatalf("KUBERC=off: %+v", rows)
	}
	// Without a dkctl exec command there is nothing to check.
	writeDkctlKubeconfig(t, p, exe)
	if err := os.Remove(p.Kubeconfig()); err != nil {
		t.Fatal(err)
	}
	if rows := rowsFor(map[string]string{"KUBERC": custom}); len(rows) != 0 {
		t.Fatalf("no dkctl kubeconfig: %+v", rows)
	}
}

// An explicit $KUBERC that is missing or unparseable makes every embedded
// kubectl call fail (FAIL); a missing default kuberc is fine, and an
// unparseable default one is only ignored by kubectl (WARN). This does
// not depend on a dkctl kubeconfig.
func TestDoctorKubercLoadErrors(t *testing.T) {
	h := isolateHomes(t)
	t.Setenv("KUBERC", "")
	p := home.Paths{Root: h}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	rowsFor := func(env map[string]string) []checkResult {
		t.Helper()
		return findRows(runDoctor(&cobra.Command{}, testDoctorEnv(t, p, "linux", env)), "kuberc")
	}
	if rows := rowsFor(nil); len(rows) != 0 {
		t.Fatalf("missing default kuberc: %+v", rows)
	}
	missing := filepath.Join(t.TempDir(), "nope-kuberc")
	rows := rowsFor(map[string]string{"KUBERC": missing})
	if len(rows) != 1 || rows[0].Level != levelFail || !strings.Contains(rows[0].Msg, "파일: "+missing) ||
		!strings.Contains(rows[0].Msg, "모두 실패") || !strings.Contains(rows[0].Fix, "KUBERC 경로를 고치거나") ||
		!strings.Contains(rows[0].Fix, "KUBERC 환경 변수를 지우세요") {
		t.Fatalf("missing $KUBERC: %+v", rows)
	}
	garbage := filepath.Join(t.TempDir(), "bad-kuberc")
	if err := os.WriteFile(garbage, []byte("garbage: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	rows = rowsFor(map[string]string{"KUBERC": garbage})
	if len(rows) != 1 || rows[0].Level != levelFail || !strings.Contains(rows[0].Msg, "파일: "+garbage) {
		t.Fatalf("garbage $KUBERC: %+v", rows)
	}
	if rows := rowsFor(map[string]string{"KUBERC": "off"}); len(rows) != 0 {
		t.Fatalf("KUBERC=off: %+v", rows)
	}
	def := filepath.Join(filepath.Dir(h), ".kube", "kuberc")
	if err := os.MkdirAll(filepath.Dir(def), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(def, []byte("garbage: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	rows = rowsFor(nil)
	if len(rows) != 1 || rows[0].Level != levelWarn || !strings.Contains(rows[0].Msg, "kuberc를 해석할 수 없어") ||
		!strings.Contains(rows[0].Msg, "파일: "+def) || rows[0].Fix != "파일을 고치거나 지우세요: "+def {
		t.Fatalf("garbage default kuberc: %+v", rows)
	}
	// A kuberc that cannot be read is a read error, not a parse error.
	if err := os.Remove(def); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(def, 0o700); err != nil {
		t.Fatal(err)
	}
	rows = rowsFor(nil)
	if len(rows) != 1 || rows[0].Level != levelWarn || !strings.Contains(rows[0].Msg, "kuberc를 읽을 수 없어") ||
		!strings.Contains(rows[0].Fix, "디렉터리를 옮기고") {
		t.Fatalf("directory default kuberc: %+v", rows)
	}
	if err := os.Remove(def); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.WriteFile(def, []byte("apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\n"), 0o000); err != nil {
			t.Fatal(err)
		}
		rows = rowsFor(nil)
		if len(rows) != 1 || rows[0].Level != levelWarn || !strings.Contains(rows[0].Msg, "kuberc를 읽을 수 없어") ||
			rows[0].Fix != "본인이 읽을 수 있게 권한을 고치거나(chmod 600) 지우세요: "+def {
			t.Fatalf("unreadable default kuberc: %+v", rows)
		}
		if err := os.Remove(def); err != nil {
			t.Fatal(err)
		}
	}
	// A valid explicit kuberc gives no row.
	good := filepath.Join(t.TempDir(), "kuberc")
	if err := os.WriteFile(good, []byte("apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rows := rowsFor(map[string]string{"KUBERC": good}); len(rows) != 0 {
		t.Fatalf("valid $KUBERC: %+v", rows)
	}
}
