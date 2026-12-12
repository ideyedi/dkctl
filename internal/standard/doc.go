// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package standard distributes the central standard configuration
// repository (spec 6.2): `config sync` fetches, verifies and validates a
// ref into ~/.dkctl/standard/current, `config apply` turns current/ into the
// dedicated kubeconfig and k9s directory, and Recover repairs a sync that
// was interrupted between its steps (6.2.6).
//
// Layout under the dkctl home (5.5.1):
//
//	standard/current/        synced repository content (.git removed)
//	standard/state.json      State (formatVersion, commit, manifest, ...)
//	standard/.stale-warned   last time StaleWarning printed
//	standard/.lock           shared by sync, apply, use and tui auto-apply
//	standard/.staging-*      in-progress fetches
//	standard/.old-<unix-ts>  previous current/ during a swap
//
// Errors that map to a specific process exit code are *Error values
// (ExitCode method); callers translate them into their own exit type.
package standard
