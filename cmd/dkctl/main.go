// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Command dkctl bundles kubectl, a k9s fork, AWS profile separation for EKS
// and standard configuration distribution in a single binary.
package main

import (
	"os"

	// Cloud auth provider plugins for client-go (imported once for all of dkctl).
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"github.com/ideyedi/dkctl/internal/cli"
	"github.com/ideyedi/dkctl/internal/dispatch"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/kubectlx"
)

func main() {
	// Early dispatch: the kubectl command tree is built only in kubectl mode
	// (its construction may exec plugins or exit on kuberc errors).
	r := dispatch.Resolve(os.Args)
	if r.Mode == dispatch.ModeKubectl {
		// "dkctl __complete --home X kubectl ...": apply the home like
		// cli.applyStripped does (children such as exec plugins inherit it).
		// An invalid value is ignored: completion then uses the default home.
		if r.Home != "" {
			if p, err := home.Resolve(r.Home); err == nil {
				_ = os.Setenv(home.EnvHome, p.Root)
			}
		}
		os.Exit(kubectlx.Run(r.Args, kubectlx.Options{ViaArgv0: r.ViaArgv0}))
	}
	os.Exit(cli.Execute(r.Args))
}
