// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package fsutil

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// Modes TightenTree enforces (spec 5.5.1).
const (
	PrivateDirMode  fs.FileMode = 0o700
	PrivateFileMode fs.FileMode = 0o600
)

// TightenTree restricts root and everything below it to the owner, for
// trees that other code (client-go's disk cache, k9s, git) creates with
// looser modes:
//
//   - a directory whose mode is not exactly 0700 becomes 0700 (so the owner
//     can still walk it);
//   - a regular file with any bit outside 0600 (group/other bits or the
//     owner's execute bit) becomes 0600; a stricter file (0400) is kept.
//
// Symbolic links are neither followed nor changed (root included), and
// other file types are left alone. On Unix the mode is changed through a
// descriptor opened with O_NOFOLLOW, so an entry swapped for a link during
// the walk is skipped rather than followed.
//
// A missing root is not an error. The walk continues past errors and
// returns the first one. On Windows it does nothing: Go's file modes do not
// reflect ACLs there.
func TightenTree(root string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	w := &tightenWalk{}
	w.dir(root, ".")
	return w.first
}

// TightenTreeStamped is TightenTree for a tree that is tightened again and
// again (the kubectl cache, before and after every run): it only reads the
// directories that changed since the last complete walk.
//
// stamp is a file outside root. It records, for every directory the last
// complete walk saw (the root included), the directory's modification
// time, status-change time, inode and device, and its subdirectories.
// Every directory is still checked itself (one lstat each, starting at the
// root). A directory is read, and its files checked, unless it is 0700 and
// all four values are exactly the recorded ones; any difference counts as
// a change, whichever way a time moved, so a clock stepped back or a tree
// moved in with old times is read. Adding, renaming or removing an entry
// changes the times of its directory; a directory moved or restored into
// place is another inode with a new status-change time, which no tool can
// set back. For an unchanged directory the walk goes on into the
// subdirectories the stamp lists for it, each checked the same way.
//
// This is correct for trees that change by adding, renaming or replacing
// entries, as client-go's caches do (temporary file, chmod, rename).
// Changing the mode of an existing file in place is not detected: it does
// not touch the directory.
//
// A directory is recorded only if both its times are older than the walk's
// start, so an entry added within the same timestamp tick as the lstat is
// not missed (the start time comes from the file system, from a probe file
// created and removed next to stamp, so it has the same clock and
// resolution). Where the inode and status-change time cannot be read (no
// Unix stat), nothing is recorded and every call is a full walk.
//
// Without a usable stamp the whole tree is walked like TightenTree. The
// stamp is replaced (atomically) only after a walk without errors; a
// failed walk removes it, and an interrupted one leaves the older stamp,
// so the next call covers the same entries again. On Windows it does
// nothing, like TightenTree.
func TightenTreeStamped(root, stamp string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	w := &tightenWalk{known: readStamp(stamp)}
	start, probeErr := fsNow(filepath.Dir(stamp))
	if probeErr == nil {
		// Without a start time nothing can be recorded safely; the old
		// stamp still holds (a recorded directory is read whenever it
		// differs).
		w.record = map[string]dirRecord{}
		w.start = start.UnixNano()
	}
	w.dir(root, ".")
	if w.first != nil {
		// The next call walks everything again.
		_ = os.Remove(stamp)
		return w.first
	}
	if w.record == nil {
		return nil
	}
	if err := writeStamp(stamp, w.record); err != nil {
		_ = os.Remove(stamp)
	}
	return nil
}

// dirRecord is what the stamp keeps for one directory.
type dirRecord struct {
	MTime int64    `json:"mtime"` // modification time, Unix nanoseconds
	CTime int64    `json:"ctime"` // status-change time, Unix nanoseconds
	Ino   uint64   `json:"ino"`
	Dev   uint64   `json:"dev"`
	Subs  []string `json:"subs,omitempty"` // subdirectory names
}

// same reports whether r and o describe the same, unchanged directory
// (the subdirectory lists are not compared).
func (r dirRecord) same(o dirRecord) bool {
	return r.MTime == o.MTime && r.CTime == o.CTime && r.Ino == o.Ino && r.Dev == o.Dev
}

// tightenWalk is one TightenTree or TightenTreeStamped walk.
type tightenWalk struct {
	known  map[string]dirRecord // from the stamp (nil: read every directory)
	record map[string]dirRecord // for the new stamp (nil: not kept)
	start  int64                // file-system time the walk started, Unix ns
	first  error
}

func (w *tightenWalk) keep(err error) {
	if w.first == nil && err != nil {
		w.first = err
	}
}

// dir tightens the directory path (rel is its slash-separated path from
// the root, "." for the root) and what is below it.
func (w *tightenWalk) dir(path, rel string) {
	fi, err := os.Lstat(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			w.keep(err)
		}
		return
	}
	if !fi.IsDir() {
		return // a symbolic link (root included) or a non-directory
	}
	perm := fi.Mode().Perm()
	if perm != PrivateDirMode {
		w.keep(chmodNoFollow(path, true, PrivateDirMode))
	}
	cur, haveID := dirStat(fi)
	rec, isKnown := w.known[rel]
	subs := rec.Subs
	if !isKnown || !haveID || perm != PrivateDirMode || !rec.same(cur) {
		var ok bool
		if subs, ok = w.read(path); !ok {
			return
		}
	}
	// A chmod above changed the status-change time; such a directory is
	// recorded by the next walk.
	if w.record != nil && haveID && perm == PrivateDirMode &&
		cur.MTime < w.start && cur.CTime < w.start && recordable(subs) {
		cur.Subs = subs
		w.record[rel] = cur
	}
	for _, name := range subs {
		w.dir(filepath.Join(path, name), pathJoin(rel, name))
	}
}

// read lists the directory path, tightens its regular files and returns
// its subdirectories (not symbolic links to directories).
func (w *tightenWalk) read(path string) ([]string, bool) {
	f, err := os.Open(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			w.keep(err)
		}
		return nil, false
	}
	ents, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		w.keep(err)
		return nil, false
	}
	var subs []string
	for _, e := range ents {
		switch t := e.Type(); {
		case t.IsDir():
			subs = append(subs, e.Name())
		case t.IsRegular():
			info, err := e.Info()
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					w.keep(err)
				}
				continue
			}
			if !info.Mode().IsRegular() {
				continue // replaced since the listing
			}
			if info.Mode().Perm()&^PrivateFileMode != 0 {
				w.keep(chmodNoFollow(filepath.Join(path, e.Name()), false, PrivateFileMode))
			}
		}
	}
	return subs, true
}

func pathJoin(rel, name string) string {
	if rel == "." {
		return name
	}
	return rel + "/" + name
}

// recordable reports whether names survive the JSON stamp unchanged. A
// directory with other names is left out and read again next time.
func recordable(names []string) bool {
	for _, n := range names {
		if !utf8.ValidString(n) || strings.Contains(n, "/") {
			return false
		}
	}
	return true
}

// stampVersion is the format of the TightenTreeStamped stamp.
const stampVersion = 2

type stampFile struct {
	Version int                  `json:"version"`
	Dirs    map[string]dirRecord `json:"dirs"`
}

// readStamp returns the directory records of stamp, or nil if it is
// missing, not a regular file, not readable or of another version.
func readStamp(stamp string) map[string]dirRecord {
	fi, err := os.Lstat(stamp)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	data, err := os.ReadFile(stamp)
	if err != nil {
		return nil
	}
	var sf stampFile
	if json.Unmarshal(data, &sf) != nil || sf.Version != stampVersion {
		return nil
	}
	return sf.Dirs
}

// fsNow returns the file system's current time in dir, read from the
// modification time of a probe file that is removed again.
func fsNow(dir string) (time.Time, error) {
	f, err := os.CreateTemp(dir, ".tighten-probe-*")
	if err != nil {
		return time.Time{}, err
	}
	name := f.Name()
	defer func() { _ = os.Remove(name) }()
	fi, err := f.Stat()
	_ = f.Close()
	if err != nil {
		return time.Time{}, err
	}
	return fi.ModTime(), nil
}

// writeStamp atomically replaces stamp (0600) with dirs.
func writeStamp(stamp string, dirs map[string]dirRecord) error {
	data, err := json.Marshal(stampFile{Version: stampVersion, Dirs: dirs})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(stamp), "."+filepath.Base(stamp)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = Rename(tmp, stamp)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
