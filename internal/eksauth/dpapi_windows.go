// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build windows

package eksauth

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// protect encrypts b with DPAPI (CurrentUser scope) so that cache files are
// only readable by the same Windows user.
func protect(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("빈 데이터")
	}
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]} //nolint:gosec // cache files are far below 4 GiB
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))    //nolint:errcheck,gosec // DPAPI output must be freed with LocalFree
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil //nolint:gosec // out is the DPAPI blob of out.Size bytes
}

// unprotect decrypts data produced by protect.
func unprotect(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("빈 데이터")
	}
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]} //nolint:gosec // cache files are far below 4 GiB
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))    //nolint:errcheck,gosec // DPAPI output must be freed with LocalFree
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil //nolint:gosec // out is the DPAPI blob of out.Size bytes
}
