// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"errors"
	"os"
	"strings"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/logx"
)

// GlobalFlags are the dkctl global flags consumed by StripGlobalFlags.
type GlobalFlags struct {
	Home     string
	LogLevel string
}

// ErrMissingFlagValue is returned when --home or --log-level is the last token.
var ErrMissingFlagValue = errors.New("플래그 값이 없습니다")

// StripGlobalFlags consumes, from the front of args only, consecutive
// "--home X", "--home=X", "--log-level X" and "--log-level=X" tokens and
// stops at the first token of any other form. It is used by the
// DisableFlagParsing subcommands (kubectl, tui), for which cobra parses
// neither local nor inherited flags. The returned rest is never nil.
func StripGlobalFlags(args []string) (GlobalFlags, []string, error) {
	var g GlobalFlags
	i := 0
	for i < len(args) {
		a := args[i]
		switch {
		case a == "--home" || a == "--log-level":
			val := ""
			if i+1 < len(args) {
				val = args[i+1]
			}
			if val == "" {
				return g, nil, Exit(1, errors.Join(ErrMissingFlagValue, errors.New(a)))
			}
			if a == "--home" {
				g.Home = val
			} else {
				g.LogLevel = val
			}
			i += 2
		case strings.HasPrefix(a, "--home="):
			g.Home = strings.TrimPrefix(a, "--home=")
			if g.Home == "" {
				return g, nil, Exit(1, errors.Join(ErrMissingFlagValue, errors.New("--home")))
			}
			i++
		case strings.HasPrefix(a, "--log-level="):
			g.LogLevel = strings.TrimPrefix(a, "--log-level=")
			if g.LogLevel == "" {
				return g, nil, Exit(1, errors.Join(ErrMissingFlagValue, errors.New("--log-level")))
			}
			i++
		default:
			rest := make([]string, len(args)-i)
			copy(rest, args[i:])
			return g, rest, nil
		}
	}
	return g, []string{}, nil
}

// applyStripped applies stripped global flags: --home goes to DKCTL_HOME
// (inherited by children) and --log-level to the dkctl logger.
func (a *App) applyStripped(g GlobalFlags) error {
	if g.LogLevel != "" {
		if err := logx.SetLevel(g.LogLevel); err != nil {
			return Exit(1, err)
		}
	}
	if g.Home != "" {
		p, err := home.Resolve(g.Home)
		if err != nil {
			return err
		}
		a.paths = &p
		if err := os.Setenv(home.EnvHome, p.Root); err != nil {
			return err
		}
	}
	return nil
}
