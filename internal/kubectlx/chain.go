// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package kubectlx

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
)

// EnvKubeconfigMode disables the KUBECONFIG chain when set to "passthrough".
const EnvKubeconfigMode = "DKCTL_KUBECONFIG_MODE"

// ModePassthrough is the only accepted non-empty EnvKubeconfigMode value.
const ModePassthrough = "passthrough"

var (
	// modeWarnOut and modeWarnOnce are replaceable in tests.
	modeWarnOut  io.Writer = os.Stderr
	modeWarnOnce sync.Once
)

// Passthrough reports whether DKCTL_KUBECONFIG_MODE=passthrough is set
// (spec 5.5.3: the KUBECONFIG chain is not set up). Any other non-empty
// value is not a mode dkctl knows: it is ignored (the chain is used), and
// a warning saying so is written to stderr once per process, so that a
// typo such as "Passthrough" does not leave the dkctl contexts active
// without notice.
func Passthrough() bool {
	v := os.Getenv(EnvKubeconfigMode)
	if v != "" && v != ModePassthrough {
		modeWarnOnce.Do(func() {
			fmt.Fprintf(modeWarnOut, "경고: %s=%q 값은 알 수 없어 무시하고 dkctl KUBECONFIG 체인을 씁니다(지원 값: %s)\n",
				EnvKubeconfigMode, v, ModePassthrough)
		})
	}
	return v == ModePassthrough
}

// EmptyKubeconfig is written when the dedicated kubeconfig does not exist.
const EmptyKubeconfig = "apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\npreferences: {}\ncurrent-context: \"\"\n"

// EnsureKubeconfig creates the dedicated kubeconfig (empty Config) if it is
// missing, so that kubectl config writes land in it rather than in user
// files even before the first sync.
func EnsureKubeconfig(p home.Paths) error {
	path := p.Kubeconfig()
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := fsutil.EnsureDir(p.Root); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, home.FilePerm)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	_, werr := f.WriteString(EmptyKubeconfig)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

// HasKubeconfigFlag reports whether args contain --kubeconfig (either
// "--kubeconfig X" or "--kubeconfig=X"). Parsing stops at "--".
func HasKubeconfigFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--kubeconfig" || strings.HasPrefix(a, "--kubeconfig=") {
			return true
		}
	}
	return false
}

// ChainValue computes the KUBECONFIG chain:
//
//	<dkctl kubeconfig> <sep> (existing KUBECONFIG, or ~/.kube/config if it exists)
//
// Entries of the existing KUBECONFIG that do not exist are dropped, and the
// dkctl kubeconfig is not duplicated.
func ChainValue(p home.Paths, existing string) string {
	sep := string(os.PathListSeparator)
	dk := p.Kubeconfig()
	out := []string{dk}
	seen := map[string]bool{filepath.Clean(dk): true}
	add := func(f string) {
		if f == "" {
			return
		}
		c := filepath.Clean(f)
		if seen[c] {
			return
		}
		if _, err := os.Stat(f); err != nil { //nolint:gosec // KUBECONFIG entries are user-chosen paths
			return
		}
		seen[c] = true
		out = append(out, f)
	}
	if existing != "" {
		for _, f := range filepath.SplitList(existing) {
			add(f)
		}
	} else if uh := home.UserHome(); uh != "" {
		add(filepath.Join(uh, ".kube", "config"))
	}
	return strings.Join(out, sep)
}

// ApplyKubeconfigChain sets KUBECONFIG for the current process unless the
// user passed --kubeconfig or DKCTL_KUBECONFIG_MODE=passthrough. It always
// makes sure the dedicated kubeconfig exists first.
func ApplyKubeconfigChain(p home.Paths, args []string) error {
	if HasKubeconfigFlag(args) || Passthrough() {
		return nil
	}
	if err := EnsureKubeconfig(p); err != nil {
		return err
	}
	return os.Setenv("KUBECONFIG", ChainValue(p, os.Getenv("KUBECONFIG")))
}
