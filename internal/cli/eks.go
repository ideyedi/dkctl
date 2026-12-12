// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"context"
	"os"

	"github.com/spf13/cobra"

	"github.com/ideyedi/dkctl/internal/eksauth"
	"github.com/ideyedi/dkctl/internal/logx"
)

func init() { register(newEKSCmd) }

func newEKSCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "eks",
		Short: "EKS 인증",
	}
	cmd.AddCommand(newEKSTokenCmd(app))
	return cmd
}

// newEKSTokenCmd is the kubeconfig exec credential plugin. It reads no
// dkctl configuration: everything it needs is in its arguments, so that it
// stays fast. stdout carries exactly one ExecCredential JSON document;
// prompts, hints and logs go to stderr.
func newEKSTokenCmd(app *App) *cobra.Command {
	var req eksauth.Request
	cmd := &cobra.Command{
		Use:   "token --cluster-name N --region R --profile P",
		Short: "kubeconfig exec credential 플러그인: EKS 토큰을 발급합니다",
		Long: `kubeconfig exec credential 플러그인입니다. 사람이 직접 호출할 일은 없습니다.
stdout에는 ExecCredential JSON 하나만 출력하고, 프롬프트와 안내는 stderr로 보냅니다.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := app.Paths()
			if err != nil {
				return err
			}
			info, err := eksauth.ParseExecInfo(os.Getenv(eksauth.EnvExecInfo))
			if err != nil {
				return Exit(1, err)
			}
			iss := &eksauth.Issuer{Paths: p, ExecInfo: info, Stdin: app.In, Stderr: app.ErrOut}
			tok, err := iss.Token(context.Background(), req)
			if err != nil {
				return Exit(1, err)
			}
			logx.Debug("exec credential", "token", eksauth.TokenFingerprint(tok.Value), "cached", tok.FromCache)
			return eksauth.WriteExecCredential(app.Out, info.APIVersion, tok.Value, tok.Expiration)
		},
	}
	f := cmd.Flags()
	f.StringVar(&req.EKSName, "cluster-name", "", "EKS 클러스터 이름 (x-k8s-aws-id)")
	f.StringVar(&req.Region, "region", "", "AWS 리전")
	f.StringVar(&req.Profile, "profile", "", "AWS 프로필")
	for _, n := range []string{"cluster-name", "region", "profile"} {
		_ = cmd.MarkFlagRequired(n)
	}
	return cmd
}
