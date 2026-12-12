// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package eksauth

// DirSecure reports why dir is unsafe for caches (5.5.1): on Unix it must
// be owned by the current user and not writable by group or others. It
// returns nil on Windows, where the profile ACL and DPAPI protect caches.
func DirSecure(dir string) error { return dirSecure(dir) }
