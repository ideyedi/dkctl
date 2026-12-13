// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/buildinfo"
	"github.com/ideyedi/dkctl/internal/standard"
	"github.com/ideyedi/dkctl/internal/userconfig"
)

// StandardCommitFunc returns the applied standard configuration commit, if
// any. It is set by the standard package wiring to avoid an import cycle.
var StandardCommitFunc func(app *App) string

func init() { register(newVersionCmd) }

func newVersionCmd(app *App) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "version",
		Short: "dkctl, 내장 kubectl, k9s 포크 버전과 표준 설정 커밋을 출력합니다",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			info := buildinfo.Get()
			if StandardCommitFunc != nil {
				info.StandardCommit = StandardCommitFunc(app)
			}
			info.ConfigRepo, info.ConfigRef = effectiveConfigSource(app, info.ConfigRepo, info.ConfigRef)
			switch output {
			case "json":
				b, err := json.MarshalIndent(info, "", "  ")
				if err != nil {
					return err
				}
				fmt.Fprintln(app.Out, string(b))
			case "", "text":
				fmt.Fprintf(app.Out, "dkctl:    %s (commit %s, built %s)\n", info.Version, info.Commit, info.Date)
				fmt.Fprintf(app.Out, "kubectl:  %s\n", info.Kubectl)
				fmt.Fprintf(app.Out, "k9s:      %s\n", info.K9s)
				std := info.StandardCommit
				if std == "" {
					std = "(동기화 안 됨)"
				}
				fmt.Fprintf(app.Out, "standard: %s\n", std)
			default:
				return Exit(1, badFlagValue(cmd, "-o", output, "text, json"))
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "출력 형식: text|json")
	return cmd
}

// effectiveConfigSource returns the standard configuration repository and
// ref in effect, so that standardCommit is attributed to the right
// repository: state.json of the last sync (already redacted), else the
// config.yaml pin (redacted), else the build defaults.
func effectiveConfigSource(app *App, repo, ref string) (string, string) {
	p, err := app.Paths()
	if err != nil {
		return repo, ref
	}
	if st, err := standard.LoadState(p); err == nil {
		if st.Repo != "" {
			repo = st.Repo
		}
		if st.Ref != "" {
			ref = st.Ref
		}
		return repo, ref
	}
	if uc, err := userconfig.LoadFrom(p); err == nil {
		if uc.Standard.Repo != "" {
			repo = standard.RedactURL(uc.Standard.Repo)
		}
		if uc.Standard.Ref != "" {
			ref = uc.Standard.Ref
		}
	}
	return repo, ref
}
