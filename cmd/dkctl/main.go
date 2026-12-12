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
	"github.com/ideyedi/dkctl/internal/kubectlx"
)

func main() {
	// Early dispatch: the kubectl command tree is built only in kubectl mode
	// (its construction may exec plugins or exit on kuberc errors).
	r := dispatch.Resolve(os.Args)
	if r.Mode == dispatch.ModeKubectl {
		os.Exit(kubectlx.Run(r.Args, kubectlx.Options{ViaArgv0: r.ViaArgv0}))
	}
	os.Exit(cli.Execute(r.Args))
}
