// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package cli defines the dkctl cobra command tree.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/logx"
)

// App carries state shared by all commands.
type App struct {
	Out    io.Writer
	ErrOut io.Writer
	In     io.Reader

	homeFlag string
	logLevel string
	paths    *home.Paths
}

// Paths resolves (once) and returns the dkctl home layout.
func (a *App) Paths() (home.Paths, error) {
	if a.paths != nil {
		return *a.paths, nil
	}
	p, err := home.Resolve(a.homeFlag)
	if err != nil {
		return home.Paths{}, err
	}
	a.paths = &p
	return p, nil
}

// ExitError carries a specific process exit code.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit code %d", e.Code)
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }

// Exit wraps err with an exit code.
func Exit(code int, err error) error { return &ExitError{Code: code, Err: err} }

// ExitCode maps an error to a process exit code.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	// Errors from other packages (e.g. standard.Error) may carry a code.
	var ec interface{ ExitCode() int }
	if errors.As(err, &ec) {
		return ec.ExitCode()
	}
	return 1
}

// applyGlobals applies --home and --log-level to the process.
func (a *App) applyGlobals() error {
	if err := logx.SetLevel(a.logLevel); err != nil {
		return Exit(1, err)
	}
	if a.homeFlag != "" {
		p, err := home.Resolve(a.homeFlag)
		if err != nil {
			return err
		}
		a.paths = &p
		// Propagate to children (kubectl exec plugins, k9s, shims).
		_ = os.Setenv(home.EnvHome, p.Root)
	}
	return nil
}

// NewRootCommand builds the dkctl command tree.
func NewRootCommand(app *App) *cobra.Command {
	if app.Out == nil {
		app.Out = os.Stdout
	}
	if app.ErrOut == nil {
		app.ErrOut = os.Stderr
	}
	if app.In == nil {
		app.In = os.Stdin
	}
	root := &cobra.Command{
		Use:           "dkctl",
		Short:         "EKS 운영 도구 묶음: kubectl, k9s, AWS 프로필 권한 분리, 표준 설정 배포",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if f := cmd.Flags().Lookup("home"); f != nil && f.Changed && app.homeFlag == "" {
				return Exit(1, errors.Join(ErrMissingFlagValue, errors.New("--home")))
			}
			return app.applyGlobals()
		},
	}
	root.SetOut(app.Out)
	root.SetErr(app.ErrOut)
	root.SetIn(app.In)
	root.PersistentFlags().StringVar(&app.homeFlag, "home", "", "dkctl 홈 디렉터리 (기본값: $DKCTL_HOME, 그다음 <사용자 홈>/.dkctl)")
	root.PersistentFlags().StringVar(&app.logLevel, "log-level", "warn", "로그 레벨: error|warn|info|debug")

	for _, add := range commandBuilders {
		root.AddCommand(add(app))
	}
	return root
}

// commandBuilders is filled by each command file's init().
var commandBuilders []func(*App) *cobra.Command

func register(f func(*App) *cobra.Command) { commandBuilders = append(commandBuilders, f) }

// Execute runs the dkctl root command with args (without argv[0]) and
// returns the process exit code.
func Execute(args []string) int {
	app := &App{}
	root := NewRootCommand(app)
	if args == nil {
		args = []string{}
	}
	root.SetArgs(args)
	err := root.Execute()
	if err != nil {
		var ee *ExitError
		if !errors.As(err, &ee) || ee.Err != nil {
			fmt.Fprintf(app.ErrOut, "오류: %v\n", err)
		}
	}
	return ExitCode(err)
}
