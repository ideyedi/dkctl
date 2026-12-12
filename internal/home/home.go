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

// Resolve determines the dkctl home. Precedence: flagValue (the --home
// flag), then $DKCTL_HOME, then <user home>/.dkctl. The result is absolute.
func Resolve(flagValue string) (Paths, error) {
	dir := flagValue
	if dir == "" {
		dir = os.Getenv(EnvHome)
	}
	if dir == "" {
		uh := UserHome()
		if uh == "" {
			return Paths{}, errors.New("사용자 홈 디렉터리를 찾을 수 없습니다. DKCTL_HOME을 지정하세요")
		}
		dir = filepath.Join(uh, DirName)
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
	return Paths{Root: abs}, nil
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
