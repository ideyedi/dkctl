// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build unix

package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// chmodNoFollow sets mode on path without following a symbolic link. It
// opens path with O_NOFOLLOW, checks that it is still the expected type and
// changes the mode through the descriptor. An entry that became a link or
// changed type is skipped. When the owner cannot open the entry (no read
// permission), it falls back to Lstat + Chmod.
func chmodNoFollow(path string, dir bool, mode fs.FileMode) error {
	flags := os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if dir {
		flags |= syscall.O_DIRECTORY
	}
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		switch {
		case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.ENOTDIR), errors.Is(err, fs.ErrNotExist):
			return nil // replaced by a link or another type, or removed
		case errors.Is(err, fs.ErrPermission):
			return chmodLstat(path, dir, mode)
		}
		return err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !sameKind(fi, dir) {
		return nil
	}
	return f.Chmod(mode)
}

// chmodLstat is the fallback for entries the owner cannot open: it checks
// the entry with Lstat right before os.Chmod (which follows links).
func chmodLstat(path string, dir bool, mode fs.FileMode) error {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if !sameKind(fi, dir) {
		return nil
	}
	return os.Chmod(path, mode)
}

func sameKind(fi fs.FileInfo, dir bool) bool {
	if dir {
		return fi.IsDir()
	}
	return fi.Mode().IsRegular()
}
