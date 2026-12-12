// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package buildinfo holds build-time metadata injected through -ldflags -X.
package buildinfo

// Values injected at link time. The defaults are what a plain `go build`
// (or `go run`) produces.
var (
	// Version is the dkctl version (from the git tag via GoReleaser). Empty or
	// "dev" for local builds.
	Version = "dev"
	// Commit is the dkctl source commit.
	Commit = "unknown"
	// Date is the build date (RFC3339).
	Date = "unknown"
	// KubectlVersion is the version reported by the embedded kubectl.
	KubectlVersion = "v1.37.4"
	// K9sVersion is the version of the embedded k9s fork.
	K9sVersion = "unknown"
	// ConfigRepoURL is the default standard configuration repository.
	ConfigRepoURL = "https://github.com/ideyedi/dkctl-config.git"
	// DefaultConfigRef is the default ref of the standard configuration repository.
	DefaultConfigRef = "stable"
)

// Info is a snapshot of the build metadata.
type Info struct {
	Version        string `json:"version"`
	Commit         string `json:"commit"`
	Date           string `json:"date"`
	Kubectl        string `json:"kubectl"`
	K9s            string `json:"k9s"`
	ConfigRepo     string `json:"configRepo"`
	ConfigRef      string `json:"configRef"`
	StandardCommit string `json:"standardCommit,omitempty"`
}

// Get returns the current build metadata.
func Get() Info {
	return Info{
		Version:    Version,
		Commit:     Commit,
		Date:       Date,
		Kubectl:    KubectlVersion,
		K9s:        K9sVersion,
		ConfigRepo: ConfigRepoURL,
		ConfigRef:  DefaultConfigRef,
	}
}
