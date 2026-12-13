// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/standard"
)

func init() { register(newAuthCmd) }

// authSubcommands lets the standard-config wiring add `auth profiles`.
var authSubcommands []func(app *App) *cobra.Command

func newAuthCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "AWS 인증 상태를 확인합니다",
	}
	cmd.AddCommand(newAuthWhoamiCmd(app))
	for _, b := range authSubcommands {
		cmd.AddCommand(b(app))
	}
	return cmd
}

func newAuthWhoamiCmd(app *App) *cobra.Command {
	var ctxName string
	cmd := &cobra.Command{
		Use:   "whoami [--context X]",
		Short: "컨텍스트가 쓰는 AWS 프로필의 IAM 주체를 출력합니다",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			t, err := contextTarget(chainFiles(p, nil), ctxName)
			if err != nil {
				return Exit(1, err)
			}
			iss := newIssuer(p, app.ErrOut)
			iss.Stdin = app.In
			out, err := iss.CallerIdentity(context.Background(), t.Request)
			if err != nil {
				return Exit(1, err)
			}
			fmt.Fprintf(app.Out, "Profile: %s\nAccount: %s\nArn:     %s\nUserId:  %s\n",
				t.Profile, aws.ToString(out.Account), aws.ToString(out.Arn), aws.ToString(out.UserId))
			// The synced catalog is optional here: without it there is
			// nothing to compare with.
			if ld, err := standard.LoadCurrent(p); err == nil && ld.Catalog != nil {
				if w := accountMismatchWarning(ld.Catalog.Find(t.Cluster), aws.ToString(out.Account)); w != "" {
					fmt.Fprintln(app.ErrOut, w)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&ctxName, "context", "", "컨텍스트 이름 (기본값: current-context)")
	return cmd
}
