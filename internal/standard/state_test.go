// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package standard

import (
	"context"
	"encoding/json"
	"errors"
	"os"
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
