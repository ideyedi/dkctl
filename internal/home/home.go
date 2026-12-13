// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package home resolves the user home directory and every path dkctl uses
// under its own home directory (DKCTL_HOME, default <user home>/.dkctl).
package home

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"k8s.io/client-go/util/homedir"
)

// EnvHome is the environment variable that overrides the dkctl home.
const EnvHome = "DKCTL_HOME"

// DirName is the default dkctl home directory name under the user home.
const DirName = ".dkctl"

// UserHome returns the user home directory using exactly the same rules as
// client-go's homedir.HomeDir(), so that dkctl and the embedded kubectl agree
// on where ~/.kube/config lives (on Windows this is usually %USERPROFILE%).
func UserHome() string {
	return homedir.HomeDir()
}

// Paths is the resolved dkctl home layout.
type Paths struct {
	// Root is the absolute dkctl home directory.
	Root string
}

// errNoUserHome is returned when the user home is needed but unknown.
var errNoUserHome = errors.New("사용자 홈 디렉터리를 찾을 수 없습니다. DKCTL_HOME을 지정하세요")

// ErrNotDir is matched (errors.Is) by the error Resolve returns when the
// dkctl home exists but is not a directory, or is a dangling symlink.
var ErrNotDir = errors.New("dkctl 홈이 디렉터리가 아닙니다")

type notDirError struct{ msg string }

func (e *notDirError) Error() string        { return e.msg }
func (e *notDirError) Is(target error) bool { return target == ErrNotDir }

// Resolve determines the dkctl home. Precedence: flagValue (the --home
// flag), then $DKCTL_HOME, then <user home>/.dkctl. A leading "~" (the
// shell does not expand it after "--home=" or in a quoted DKCTL_HOME) is
// the user home. The result is absolute. An existing path that is not a
// directory, or a dangling symlink, is an error.
func Resolve(flagValue string) (Paths, error) {
	dir := flagValue
	if dir == "" {
		dir = os.Getenv(EnvHome)
	}
	if dir == "" {
		uh := UserHome()
		if uh == "" {
			return Paths{}, errNoUserHome
		}
		dir = filepath.Join(uh, DirName)
	}
	dir, err := expandTilde(dir, runtime.GOOS)
	if err != nil {
		return Paths{}, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Paths{}, err
	}
	abs = filepath.Clean(abs)
	// The dkctl kubeconfig is placed in a KUBECONFIG path list, so the home
	// must not contain the list separator (':' on Unix, ';' on Windows).
	if strings.ContainsRune(abs, os.PathListSeparator) {
		return Paths{}, fmt.Errorf("dkctl 홈 경로에 %q 문자를 쓸 수 없습니다: %s", os.PathListSeparator, abs)
	}
	if err := checkDir(abs); err != nil {
		return Paths{}, err
	}
	return Paths{Root: abs}, nil
}

// expandTilde replaces a leading "~", "~/" (and `~\` on Windows) with the
// user home. "~user" forms are left alone.
func expandTilde(dir, goos string) (string, error) {
	rest, ok := strings.CutPrefix(dir, "~")
	if !ok {
		return dir, nil
	}
	if rest != "" && rest[0] != '/' && (goos != "windows" || rest[0] != '\\') {
		return dir, nil
	}
	uh := UserHome()
	if uh == "" {
		return "", errNoUserHome
	}
	return uh + rest, nil
}

// checkDir rejects a home that exists but is not a directory (following
// symlinks) and a dangling symlink. A missing path is fine: it is created
// on first write.
func checkDir(abs string) error {
	fi, err := os.Stat(abs) //nolint:gosec // G703: the user names the dkctl home
	switch {
	case err == nil && !fi.IsDir():
		return &notDirError{fmt.Sprintf("dkctl 홈이 디렉터리가 아닙니다: %q. --home 또는 DKCTL_HOME으로 다른 경로를 지정하세요", abs)}
	case errors.Is(err, os.ErrNotExist):
		if li, lerr := os.Lstat(abs); lerr == nil && li.Mode()&os.ModeSymlink != 0 { //nolint:gosec // G703: as above
			return &notDirError{fmt.Sprintf("dkctl 홈이 없는 경로를 가리키는 심볼릭 링크입니다: %q. 링크를 지우거나 --home 또는 DKCTL_HOME으로 다른 경로를 지정하세요", abs)}
		}
	}
	return nil
}

// MustResolve is Resolve that falls back to a relative ".dkctl" on error.
// It is only meant for help/usage output.
func MustResolve(flagValue string) Paths {
	p, err := Resolve(flagValue)
	if err != nil {
		return Paths{Root: DirName}
	}
	return p
}

func (p Paths) join(elem ...string) string {
	return filepath.Join(append([]string{p.Root}, elem...)...)
}

// UserConfig is ~/.dkctl/config.yaml.
func (p Paths) UserConfig() string { return p.join("config.yaml") }

// Kubeconfig is the dedicated kubeconfig ~/.dkctl/kubeconfig.
func (p Paths) Kubeconfig() string { return p.join("kubeconfig") }

// K9sDir is K9S_CONFIG_DIR (~/.dkctl/k9s).
func (p Paths) K9sDir() string { return p.join("k9s") }

// K9sManaged is the managed-file manifest inside the k9s directory.
func (p Paths) K9sManaged() string { return p.join("k9s", ".dkctl-managed.json") }

// OverridesK9sDir holds personal k9s overrides merged over the standard.
func (p Paths) OverridesK9sDir() string { return p.join("overrides", "k9s") }

// StandardDir is ~/.dkctl/standard.
func (p Paths) StandardDir() string { return p.join("standard") }

// StandardCurrent is the synced standard repository content.
func (p Paths) StandardCurrent() string { return p.join("standard", "current") }

// StateFile is ~/.dkctl/standard/state.json.
func (p Paths) StateFile() string { return p.join("standard", "state.json") }

// StaleWarned records when the stale-standard warning was last printed.
func (p Paths) StaleWarned() string { return p.join("standard", ".stale-warned") }

// StandardLock is the lock shared by sync, apply, use and tui auto-apply.
func (p Paths) StandardLock() string { return p.join("standard", ".lock") }

// CacheDir is ~/.dkctl/cache.
func (p Paths) CacheDir() string { return p.join("cache") }

// EKSCacheDir holds EKS token caches.
func (p Paths) EKSCacheDir() string { return p.join("cache", "eks") }

// KubeCacheDir is the embedded kubectl discovery/HTTP cache (KUBECACHEDIR),
// kept under the dkctl home instead of ~/.kube/cache.
func (p Paths) KubeCacheDir() string { return p.join("cache", "kube") }

// KubeCacheStamp records the directories of the kubectl cache as the last
// tightening saw them (see fsutil.TightenTreeStamped). It is outside
// KubeCacheDir.
func (p Paths) KubeCacheStamp() string { return p.join("cache", ".kube-tightened") }

// AWSCacheDir holds MFA assume-role credential caches.
func (p Paths) AWSCacheDir() string { return p.join("cache", "aws") }

// BinDir is ~/.dkctl/bin (kubectl shim).
func (p Paths) BinDir() string { return p.join("bin") }

// ShimPath is the kubectl shim path.
func (p Paths) ShimPath() string { return p.join("bin", ShimName()) }

// ShimMeta is the shim freshness record.
func (p Paths) ShimMeta() string { return p.join("bin", ".shim.json") }

// LogsK9sDir is K9S_LOGS_DIR.
func (p Paths) LogsK9sDir() string { return p.join("logs", "k9s") }

// ShimName is the kubectl shim file name for the running OS.
func ShimName() string {
	if runtime.GOOS == "windows" {
		return "kubectl.exe"
	}
	return "kubectl"
}

// DirPerm and FilePerm are the permissions of everything dkctl creates.
const (
	DirPerm  os.FileMode = 0o700
	FilePerm os.FileMode = 0o600
)
