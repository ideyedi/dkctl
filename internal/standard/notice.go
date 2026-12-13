// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/k9scfg"
)

// staleSlack absorbs file systems that store modification times with a
// coarser precision than the state.json timestamps.
const staleSlack = 2 * time.Second

// K9sStaleNotices returns the notices `dkctl tui` prints when the k9s
// directory k9sDir does not reflect the current standard and overrides:
// personal overrides edited, or a sync made, after k9sDir was last
// rendered.
//
// Every directory apply renders keeps its own rendering time (the
// modification time of its k9s manifest, see markRendered): `config apply
// --k9s-dir ALT` or the tui auto-apply into --dkctl-k9s-dir refreshes ALT
// only, so it must not make ~/.dkctl/k9s look fresh. st is the current
// state.json.
func K9sStaleNotices(p home.Paths, k9sDir string, st *State) []string {
	if st == nil {
		return nil
	}
	isDefault := samePath(cleanAbs(k9sDir), cleanAbs(p.K9sDir()))
	var rendered time.Time
	if info, err := os.Stat(filepath.Join(k9sDir, k9scfg.ManifestFile)); err == nil {
		rendered = info.ModTime()
	} else if isDefault {
		// Rendered by a dkctl that did not mark the directory: the
		// last sync or apply rendered it.
		rendered = st.AppliedAt
		if st.SyncedAt.After(rendered) {
			rendered = st.SyncedAt
		}
	}
	if rendered.IsZero() {
		return nil // not rendered by dkctl
	}
	newer := func(t time.Time) bool { return !t.IsZero() && t.Sub(rendered) > staleSlack }
	overridesNewer := newer(newestModTime(p.OverridesK9sDir()))
	if !overridesNewer && !newer(st.SyncedAt) {
		return nil
	}
	if isDefault {
		if overridesNewer {
			return []string{fmt.Sprintf("개인 오버라이드가 마지막 apply 이후 바뀌었습니다: %s. 반영하려면 'dkctl config apply'를 실행하세요.", p.OverridesK9sDir())}
		}
		return []string{"k9s 설정이 마지막 sync보다 오래되었습니다. 'dkctl config apply'를 실행하세요."}
	}
	return []string{fmt.Sprintf("k9s 설정 디렉터리가 마지막 sync나 개인 오버라이드 변경보다 오래되었습니다: %s. 다시 만들려면 다음을 실행하세요: dkctl config apply --k9s-dir %s", k9sDir, k9sDir)}
}

// markRendered sets the modification time of the k9s manifest of dir to t,
// the time of the apply that rendered it: the renderer leaves an
// unchanged manifest alone, and K9sStaleNotices compares its time.
func markRendered(dir string, t time.Time) {
	_ = os.Chtimes(filepath.Join(dir, k9scfg.ManifestFile), t, t)
}

// newestModTime returns the newest modification time of the files under
// dir (zero when there are none).
func newestModTime(dir string) time.Time {
	var newest time.Time
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return newest
}
