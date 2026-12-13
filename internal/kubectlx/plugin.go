// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package kubectlx

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"

	kcmd "k8s.io/kubectl/pkg/cmd"
)

// EnvKubectlPath is the environment variable kubectl plugins use to call
// back into kubectl.
const EnvKubectlPath = "KUBECTL_PATH"

// PluginHandler wraps kubectl's default plugin handler:
//   - Lookup is delegated unchanged (PATH search for kubectl-<name>);
//   - Execute rewrites KUBECTL_PATH to the kubectl shim (so that
//     "$KUBECTL_PATH get pods" works), and on Windows runs the plugin as a
//     child process while preserving its exit code.
type PluginHandler struct {
	Default kcmd.PluginHandler
	// EnsureShim returns the kubectl shim path, creating it if necessary.
	EnsureShim func() (string, error)
	// Stderr receives warnings.
	Stderr io.Writer
	// BeforeExecute, if set, runs once a plugin was found, before it is
	// executed.
	BeforeExecute func()
	// exit is os.Exit (replaceable in tests).
	exit func(int)
	// goos is runtime.GOOS (replaceable in tests).
	goos string
	// unixExec executes on non-Windows platforms (default: Default.Execute).
	unixExec func(path string, args, env []string) error
}

// NewPluginHandler wraps def.
func NewPluginHandler(def kcmd.PluginHandler, ensureShim func() (string, error)) *PluginHandler {
	return &PluginHandler{Default: def, EnsureShim: ensureShim, Stderr: os.Stderr}
}

// Lookup implements kcmd.PluginHandler.
func (h *PluginHandler) Lookup(filename string) (string, bool) {
	return h.Default.Lookup(filename)
}

// PluginEnv returns env with KUBECTL_PATH pointing at the shim (or removed
// if the shim cannot be created).
func (h *PluginHandler) PluginEnv(env []string) []string {
	if h.EnsureShim != nil {
		if p, err := h.EnsureShim(); err == nil && p != "" {
			return EnvSet(env, EnvKubectlPath, p)
		} else if err != nil {
			fmt.Fprintf(h.stderr(), "경고: kubectl shim을 만들 수 없어 KUBECTL_PATH를 설정하지 않습니다: %v\n", err)
		}
	}
	return EnvUnset(env, EnvKubectlPath)
}

func (h *PluginHandler) stderr() io.Writer {
	if h.Stderr == nil {
		return os.Stderr
	}
	return h.Stderr
}

// Execute implements kcmd.PluginHandler. args does not contain argv[0].
func (h *PluginHandler) Execute(path string, args, env []string) error {
	if h.BeforeExecute != nil {
		h.BeforeExecute()
	}
	env = h.PluginEnv(env)
	goos := h.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	exit := h.exit
	if exit == nil {
		exit = os.Exit
	}
	if goos != "windows" {
		if h.unixExec != nil {
			return h.unixExec(path, args, env)
		}
		return h.Default.Execute(path, args, env)
	}
	cmd := exec.Command(path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = env
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		exit(0)
	case errors.As(err, &ee):
		exit(ee.ExitCode())
	default:
		return err
	}
	return nil
}
