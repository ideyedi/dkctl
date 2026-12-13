// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadState(t *testing.T) {
	p := newHome(t)
	if _, err := LoadState(p); !errors.Is(err, ErrNotSynced) {
		t.Fatalf("absent: %v", err)
	}
	if _, err := LoadCurrent(p); !errors.Is(err, ErrNotSynced) {
		t.Fatalf("LoadCurrent absent: %v", err)
	}
	st := installFixture(t, p, "c1")
	got, err := LoadState(p)
	if err != nil || got.Commit != "c1" || len(got.Files) != len(st.Files) || got.FormatVersion != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	l, err := LoadCurrent(p)
	if err != nil || len(l.Catalog.Clusters) != 2 || l.Standard.K9s.RWSkin != "dkctl-rw" {
		t.Fatalf("LoadCurrent: %+v %v", l, err)
	}

	writeFile(t, p.StateFile(), `{"formatVersion": 2, "commit": "x"}`)
	_, err = LoadState(p)
	if !errors.Is(err, ErrStateTooNew) || err.Error() != "표준 설정 상태 파일이 더 새로운 dkctl로 만들어졌습니다. 'dkctl config sync'로 다시 동기화하세요." || ExitCodeOf(err) != 1 {
		t.Fatalf("too new: %v", err)
	}
}

func TestStateRepoRedacted(t *testing.T) {
	p := newHome(t)
	if err := writeState(p, &State{Repo: "https://u:secret@h.example/r.git?t=1", Commit: "c"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p.StateFile())
	if strings.Contains(string(data), "secret") || !strings.Contains(string(data), "https://***@h.example/r.git") {
		t.Fatalf("state.json: %s", data)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"formatVersion", "repo", "ref", "commit", "syncedAt", "appliedAt", "schemaVersion", "dkctlVersion", "files"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("state.json lacks %s", k)
		}
	}
}

func TestStaleWarning(t *testing.T) {
	p := newHome(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if got := StaleWarning(p, now); got != "" {
		t.Fatalf("never synced: %q", got)
	}
	st := installFixture(t, p, "c1")
	st.SyncedAt = now.Add(-6 * 24 * time.Hour)
	if err := writeState(p, st); err != nil {
		t.Fatal(err)
	}
	if got := StaleWarning(p, now); got != "" {
		t.Fatalf("6 days: %q", got)
	}
	st.SyncedAt = now.Add(-8*24*time.Hour - time.Hour)
	if err := writeState(p, st); err != nil {
		t.Fatal(err)
	}
	want := "표준 설정이 8일 전에 동기화되었습니다. 'dkctl config sync'를 권장합니다."
	if got := StaleWarning(p, now); got != want {
		t.Fatalf("8 days: %q", got)
	}
	if got := StaleWarning(p, now.Add(23*time.Hour)); got != "" {
		t.Fatalf("within 24h: %q", got)
	}
	if got := StaleWarning(p, now.Add(25*time.Hour)); !strings.Contains(got, "9일 전") {
		t.Fatalf("after 24h: %q", got)
	}
}

func TestStatusInfo(t *testing.T) {
	p := newHome(t)
	s, err := StatusInfo(context.Background(), p, false)
	if err != nil || s.Synced {
		t.Fatalf("unsynced: %+v %v", s, err)
	}
	installFixture(t, p, "c1")
	writeFile(t, p.K9sManaged(), `{"files": {"a": "x", "b": "y"}}`)
	writeFile(t, p.UserConfig(), "apiVersion: dkctl/v1\nkind: UserConfig\nstandard:\n  repo: https://u:p@h.example/r.git\n  ref: \"\"\n")
	writeFile(t, p.OverridesK9sDir()+"/hotkeys.yaml", "hotKeys: {}\n")
	s, err = StatusInfo(context.Background(), p, false)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Synced || s.Commit != "c1" || s.Clusters != 2 || s.ManagedFiles != 2 || !s.OverridesUsed || !s.Pinned || s.PinnedRepo != "https://***@h.example/r.git" || s.Remote != RemoteNotChecked {
		t.Fatalf("%+v", s)
	}
}

func TestCountManaged(t *testing.T) {
	dir := t.TempDir()
	for content, want := range map[string]int{
		`["a","b","c"]`:                 3,
		`{"files":[{"path":"a"}]}`:      1,
		`{"a":"x","b":"y"}`:             2,
		`not json`:                      0,
		`{"version":1,"files":{"a":1}}`: 1,
	} {
		writeFile(t, dir+"/m.json", content)
		if got := countManaged(dir + "/m.json"); got != want {
			t.Errorf("%s: %d want %d", content, got, want)
		}
	}
}

func TestPickLsRemote(t *testing.T) {
	out := "aaa\trefs/heads/stable\nbbb\trefs/tags/v1\nccc\trefs/tags/v1^{}\n"
	if pickLsRemote(out, "stable") != "aaa" || pickLsRemote(out, "v1") != "ccc" || pickLsRemote(out, "nope") != "" {
		t.Error("pickLsRemote")
	}
}

func TestLoadStateCorruptHints(t *testing.T) {
	p := newHome(t)
	for name, content := range map[string]string{
		"syntax":     "{bad",
		"files null": `{"formatVersion":1,"commit":"c","files":null}`,
	} {
		writeFile(t, p.StateFile(), content)
		_, err := LoadState(p)
		if err == nil || !strings.HasSuffix(err.Error(), "'dkctl config sync'로 다시 동기화하세요.") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestK9sStaleNotices(t *testing.T) {
	p := newHome(t)
	st := installFixture(t, p, "c1")
	st.AppliedAt = time.Now().Add(-time.Hour)
	st.SyncedAt = st.AppliedAt
	// A default directory without a manifest (rendered by an older dkctl)
	// falls back to appliedAt.
	if n := K9sStaleNotices(p, p.K9sDir(), st); n != nil {
		t.Errorf("no overrides: %v", n)
	}
	writeFile(t, filepath.Join(p.OverridesK9sDir(), "hotkeys.yaml"), "hotKeys: {}\n")
	if n := K9sStaleNotices(p, p.K9sDir(), st); len(n) != 1 || !strings.Contains(n[0], "'dkctl config apply'") {
		t.Errorf("edited overrides: %v", n)
	}
	st.AppliedAt = time.Now().Add(time.Minute)
	if n := K9sStaleNotices(p, p.K9sDir(), st); n != nil {
		t.Errorf("applied after edit: %v", n)
	}

	alt := filepath.Join(t.TempDir(), "alt")
	if n := K9sStaleNotices(p, alt, st); n != nil {
		t.Errorf("not rendered by dkctl: %v", n)
	}
	writeFile(t, filepath.Join(alt, ".dkctl-managed.json"), "{}")
	markRendered(alt, time.Now().Add(-2*time.Hour))
	if n := K9sStaleNotices(p, alt, st); len(n) != 1 || !strings.HasSuffix(n[0], "다시 만들려면 다음을 실행하세요: dkctl config apply --k9s-dir "+alt) {
		t.Errorf("stale alternate dir: %v", n)
	}
	markRendered(alt, time.Now().Add(2*time.Minute))
	if n := K9sStaleNotices(p, alt, st); n != nil {
		t.Errorf("re-rendered alternate dir: %v", n)
	}
}

// TestK9sStaleNoticesPerDirectory checks that rendering an alternate
// directory (config apply --k9s-dir, tui --dkctl-k9s-dir) does not make
// ~/.dkctl/k9s look fresh: each directory keeps its own rendering time.
func TestK9sStaleNoticesPerDirectory(t *testing.T) {
	p := newHome(t)
	fakeExecutable(t)
	t.Setenv("DKCTL_EXTRA_ENDPOINT_HOSTS", "")
	installFixture(t, p, "c1")
	if _, err := Apply(p, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(p)
	if err != nil {
		t.Fatal(err)
	}
	if n := K9sStaleNotices(p, p.K9sDir(), st); n != nil {
		t.Fatalf("freshly applied default dir reported stale: %v", n)
	}
	// The default directory was rendered two hours ago; the overrides
	// changed an hour ago.
	markRendered(p.K9sDir(), time.Now().Add(-2*time.Hour))
	ov := filepath.Join(p.OverridesK9sDir(), "hotkeys.yaml")
	writeFile(t, ov, "hotKeys: {}\n")
	hourAgo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(ov, hourAgo, hourAgo); err != nil {
		t.Fatal(err)
	}
	alt := filepath.Join(t.TempDir(), "alt")
	if _, err := Apply(p, ApplyOptions{K9sDir: alt}); err != nil {
		t.Fatal(err)
	}
	if st, err = LoadState(p); err != nil {
		t.Fatal(err)
	}
	if n := K9sStaleNotices(p, alt, st); n != nil {
		t.Errorf("freshly applied alternate dir reported stale: %v", n)
	}
	if n := K9sStaleNotices(p, p.K9sDir(), st); len(n) != 1 || !strings.Contains(n[0], "개인 오버라이드가 마지막 apply 이후 바뀌었습니다") {
		t.Errorf("default dir not reported stale after an apply into another dir: %v", n)
	}
}

// TestUnreadableCurrent checks that a current/ that cannot be parsed is
// reported once per file name ("clusters.yaml: YAML 파싱 실패: …", not
// "clusters.yaml: clusters.yaml: …") and that config status says the
// installed standard cannot be read instead of counting 0 clusters.
func TestUnreadableCurrent(t *testing.T) {
	p := newHome(t)
	installFixture(t, p, "c1")
	writeFile(t, filepath.Join(p.StandardCurrent(), CatalogFile), "apiVersion: dkctl/v1\nkind: ClusterCatalog\nclusters: [{name: a, regoin: x, bogus: 1}]\n")
	_, err := LoadCurrent(p)
	if err == nil || !strings.HasPrefix(err.Error(), "clusters.yaml: YAML 파싱 실패: 3번째 줄: ") ||
		strings.Count(err.Error(), "clusters.yaml") != 1 || strings.Count(err.Error(), "YAML 파싱 실패") != 1 ||
		!strings.Contains(err.Error(), `"regoin"`) || !strings.Contains(err.Error(), `"bogus"`) {
		t.Fatalf("LoadCurrent: %v", err)
	}

	st, err := StatusInfo(context.Background(), p, false)
	if err != nil || !st.Synced || st.CurrentErr == nil || !strings.HasPrefix(st.CurrentErr.Error(), "clusters.yaml: YAML 파싱 실패: ") {
		t.Fatalf("StatusInfo: %+v %v", st, err)
	}

	if err := os.RemoveAll(p.StandardCurrent()); err != nil {
		t.Fatal(err)
	}
	st, err = StatusInfo(context.Background(), p, false)
	if err != nil || st.CurrentErr == nil || !strings.Contains(st.CurrentErr.Error(), "디렉터리가 없습니다") {
		t.Fatalf("StatusInfo without current/: %+v %v", st, err)
	}
}
