// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Command dkctl bundles kubectl, a k9s fork, AWS profile separation for EKS
// and standard configuration distribution in a single binary.
package main

import (
	"os"

	"github.com/ideyedi/dkctl/internal/cli"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:]))
}
