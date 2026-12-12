// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/buildinfo"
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
				return Exit(1, fmt.Errorf("지원하지 않는 출력 형식 %q (text|json)", output))
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "출력 형식: text|json")
	return cmd
}
