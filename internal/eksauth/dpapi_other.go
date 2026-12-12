// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build !windows

package eksauth

// protect is a passthrough outside Windows: cache files are protected by
// 0600 permissions and the ownership checks instead.
func protect(b []byte) ([]byte, error) { return b, nil }

// unprotect is a passthrough outside Windows.
func unprotect(b []byte) ([]byte, error) { return b, nil }
