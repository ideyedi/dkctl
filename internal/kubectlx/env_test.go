// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package kubectlx

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func withCaseInsensitive(t *testing.T, v bool) {
	t.Helper()
	old := caseInsensitiveEnv
	caseInsensitiveEnv = v
	t.Cleanup(func() { caseInsensitiveEnv = old })
}

func TestEnvGetSetUnsetCaseSensitive(t *testing.T) {
	withCaseInsensitive(t, false)
	env := []string{"A=1", "path=/lower", "PATH=/upper", "=C:=C:\\x"}
	if v, ok := EnvGet(env, "PATH"); !ok || v != "/upper" {
		t.Fatalf("EnvGet PATH = %q %v", v, ok)
	}
	if v, ok := EnvGet(env, "path"); !ok || v != "/lower" {
		t.Fatalf("EnvGet path = %q %v", v, ok)
	}
	if _, ok := EnvGet(env, "B"); ok {
		t.Fatal("B should be absent")
	}
	// '=' prefixed Windows pseudo variables stay opaque.
	if v, ok := EnvGet(env, "=C:"); !ok || v != "C:\\x" {
		t.Fatalf("EnvGet =C: = %q %v", v, ok)
	}
	got := EnvSet(env, "PATH", "/new")
	want := []string{"A=1", "path=/lower", "=C:=C:\\x", "PATH=/new"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EnvSet = %q want %q", got, want)
	}
	got = EnvSet(env, "NEW", "v")
	if got[len(got)-1] != "NEW=v" || len(got) != len(env)+1 {
		t.Fatalf("EnvSet append = %q", got)
	}
	got = EnvUnset(env, "path")
	want = []string{"A=1", "PATH=/upper", "=C:=C:\\x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EnvUnset = %q want %q", got, want)
	}
}

func TestEnvSetCaseInsensitiveKeepsFirstSpelling(t *testing.T) {
	withCaseInsensitive(t, true)
	env := []string{"Path=C:\\a", "X=1", "PATH=C:\\b"}
	got := EnvSet(env, "PATH", "C:\\new")
	want := []string{"X=1", "Path=C:\\new"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EnvSet = %q want %q", got, want)
	}
	if v, ok := EnvGet(env, "path"); !ok || v != "C:\\a" {
		t.Fatalf("EnvGet = %q %v", v, ok)
	}
	if got := EnvUnset(env, "pAtH"); !reflect.DeepEqual(got, []string{"X=1"}) {
		t.Fatalf("EnvUnset = %q", got)
	}
}

func TestEnvPrependPathWindowsMergesPathAndPATH(t *testing.T) {
	withCaseInsensitive(t, true)
	sep := string(os.PathListSeparator)
	// Paths without drive letters so the test also works where the list
	// separator is ':'.
	env := []string{`Path=\a`, "X=1", `PATH=\b`}
	got := EnvPrependPath(env, `\dk\bin`)
	v, ok := EnvGet(got, "PATH")
	if !ok || v != `\dk\bin`+sep+`\a`+sep+`\b` {
		t.Fatalf("PATH = %q", v)
	}
	n := 0
	for _, e := range got {
		if strings.HasPrefix(strings.ToUpper(e), "PATH=") {
			n++
			if !strings.HasPrefix(e, "Path=") {
				t.Fatalf("expected first key spelling Path, got %q", e)
			}
		}
	}
	if n != 1 {
		t.Fatalf("expected one PATH entry, got %d in %q", n, got)
	}
	// Already first (case-insensitive): not duplicated.
	again := EnvPrependPath(got, `\DK\BIN`)
	if v2, _ := EnvGet(again, "PATH"); v2 != v {
		t.Fatalf("duplicated: %q", v2)
	}
}

func TestEnvPrependPathUnix(t *testing.T) {
	withCaseInsensitive(t, false)
	sep := string(os.PathListSeparator)
	env := []string{"PATH=/usr/bin" + sep + "/bin", "Path=/other"}
	got := EnvPrependPath(env, "/h/bin")
	if v, _ := EnvGet(got, "PATH"); v != "/h/bin"+sep+"/usr/bin"+sep+"/bin" {
		t.Fatalf("PATH = %q", v)
	}
	// Case-sensitive: "Path" is a different variable and stays untouched.
	if v, _ := EnvGet(got, "Path"); v != "/other" {
		t.Fatalf("Path = %q", v)
	}
	again := EnvPrependPath(got, "/h/bin")
	if v, _ := EnvGet(again, "PATH"); v != "/h/bin"+sep+"/usr/bin"+sep+"/bin" {
		t.Fatalf("duplicated PATH = %q", v)
	}
	// Empty PATH: just dir.
	if v, _ := EnvGet(EnvPrependPath([]string{"A=1"}, "/h/bin"), "PATH"); v != "/h/bin" {
		t.Fatalf("empty PATH = %q", v)
	}
	// Differs only in case on Unix: prepended.
	got = EnvPrependPath([]string{"PATH=/H/BIN"}, "/h/bin")
	if v, _ := EnvGet(got, "PATH"); v != "/h/bin"+sep+"/H/BIN" {
		t.Fatalf("PATH = %q", v)
	}
}
