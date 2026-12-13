// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ideyedi/dkctl/internal/catalog"
	"github.com/ideyedi/dkctl/internal/fsutil"
	"github.com/ideyedi/dkctl/internal/home"
)

// StateFormatVersion is the state.json format this binary writes and the
// newest one it understands (5.5.1).
const StateFormatVersion = 1

// Repository file names (6.2.1).
const (
	StandardFile = "dkctl.yaml"
	CatalogFile  = "clusters.yaml"
	K9sDirName   = "k9s"
)

// State is standard/state.json (6.2.2 step 11).
type State struct {
	FormatVersion int       `json:"formatVersion"`
	Repo          string    `json:"repo"` // always redacted
	Ref           string    `json:"ref"`
	Commit        string    `json:"commit"`
	SyncedAt      time.Time `json:"syncedAt"`
	AppliedAt     time.Time `json:"appliedAt,omitempty"`
	SchemaVersion int       `json:"schemaVersion"`
	DkctlVersion  string    `json:"dkctlVersion"`
	// Files maps slash-separated paths relative to current/ to sha256 hex.
	Files map[string]string `json:"files"`
}

// resyncHint ends the errors of a corrupt state.json: sync rewrites it.
const resyncHint = "'dkctl config sync'로 다시 동기화하세요."

// LoadState reads state.json. It returns ErrNotSynced when the file does
// not exist and ErrStateTooNew when it was written by a newer dkctl.
func LoadState(p home.Paths) (*State, error) {
	data, err := os.ReadFile(p.StateFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotSynced
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("%s: 상태 파일을 읽을 수 없습니다: %w. %s", p.StateFile(), err, resyncHint)
	}
	if st.FormatVersion > StateFormatVersion {
		return nil, ErrStateTooNew
	}
	if st.FormatVersion < 1 {
		return nil, fmt.Errorf("%s: 알 수 없는 formatVersion %d. %s", p.StateFile(), st.FormatVersion, resyncHint)
	}
	if st.Files == nil {
		// Without the manifest every file of current/ would look changed.
		return nil, fmt.Errorf("%s: 상태 파일이 손상되었습니다(files 없음). %s", p.StateFile(), resyncHint)
	}
	return &st, nil
}

// writeState writes state.json atomically (0600).
func writeState(p home.Paths, st *State) error {
	st.FormatVersion = StateFormatVersion
	st.Repo = RedactURL(st.Repo)
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(p.StateFile(), append(data, '\n'), home.FilePerm)
}

// Loaded is the parsed content of standard/current.
type Loaded struct {
	Standard *catalog.Standard
	Catalog  *catalog.ClusterCatalog
	State    *State
	// Dir is the current/ directory.
	Dir string
}

// K9sDir is the k9s/ directory of the loaded standard.
func (l *Loaded) K9sDir() string { return filepath.Join(l.Dir, K9sDirName) }

// LoadCurrent reads current/dkctl.yaml and current/clusters.yaml together
// with state.json. It returns ErrNotSynced when no sync happened yet.
// The files are parsed but not re-validated.
func LoadCurrent(p home.Paths) (*Loaded, error) {
	st, err := LoadState(p)
	if err != nil {
		return nil, err
	}
	return loadDir(p.StandardCurrent(), st)
}

func loadDir(dir string, st *State) (*Loaded, error) {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotSynced
	}
	stdData, err := os.ReadFile(filepath.Join(dir, StandardFile))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", StandardFile, err)
	}
	std, err := catalog.ParseStandard(stdData)
	if err != nil {
		return nil, err // a *catalog.ValidationError naming the file
	}
	ccData, err := os.ReadFile(filepath.Join(dir, CatalogFile))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", CatalogFile, err)
	}
	cc, err := catalog.ParseCatalog(ccData)
	if err != nil {
		return nil, err // a *catalog.ValidationError naming the file
	}
	return &Loaded{Standard: std, Catalog: cc, State: st, Dir: dir}, nil
}
