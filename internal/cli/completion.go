// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"sort"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/kubeconfig"
)

// registerCompletions registers flag value completions for the whole tree
// in one place. Commands are looked up by path, so a missing command or an
// already registered flag is skipped. kubectl and tui (DisableFlagParsing)
// complete through their own paths.
func registerCompletions(app *App, root *cobra.Command) {
	fixed := func(values ...string) cobra.CompletionFunc {
		return cobra.FixedCompletions(values, cobra.ShellCompDirectiveNoFileComp)
	}
	reg := func(path []string, flag string, f cobra.CompletionFunc) {
		if c := findCommand(root, path...); c != nil && c.Flags().Lookup(flag) != nil {
			_ = c.RegisterFlagCompletionFunc(flag, f)
		}
	}
	reg(nil, "log-level", fixed("error", "warn", "info", "debug"))
	reg(nil, "home", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return nil, cobra.ShellCompDirectiveFilterDirs
	})
	reg([]string{"env"}, "shell", fixed("bash", "zsh", "fish", "powershell"))
	reg([]string{"clusters"}, "output", fixed("table", "json"))
	reg([]string{"version"}, "output", fixed("text", "json"))
	reg([]string{"auth", "whoami"}, "context", dkctlContextNames(app))
	reg([]string{"cache", "clear"}, "cluster", clusterArg(app))
}

// findCommand returns the command at path under root (root itself for an
// empty path), or nil.
func findCommand(root *cobra.Command, path ...string) *cobra.Command {
	c := root
	for _, name := range path {
		var next *cobra.Command
		for _, sub := range c.Commands() {
			if sub.Name() == name {
				next = sub
				break
			}
		}
		if next == nil {
			return nil
		}
		c = next
	}
	return c
}

// dkctlContextNames completes the dkctl-owned context names of the
// KUBECONFIG chain.
func dkctlContextNames(app *App) cobra.CompletionFunc {
	return func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		p, err := app.Paths()
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		cfg, err := kubeconfig.LoadMerged(chainFiles(p, nil))
		if err != nil || cfg == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var names []string
		for n := range cfg.Contexts {
			if kubeconfig.IsDkctlContext(cfg, n) {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		return names, cobra.ShellCompDirectiveNoFileComp
	}
}
