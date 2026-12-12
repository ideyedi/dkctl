// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	app := &App{Out: &out, ErrOut: &errb, In: strings.NewReader("")}
	root := NewRootCommand(app)
	root.SetArgs(args)
	err := root.Execute()
	if err != nil {
		errb.WriteString(err.Error())
	}
	return out.String(), errb.String(), ExitCode(err)
}

func TestVersionJSON(t *testing.T) {
	t.Setenv("DKCTL_HOME", t.TempDir())
	out, _, code := run(t, "version", "-o", "json")
	if code != 0 {
		t.Fatalf("code %d", code)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("bad json: %v\n%s", err, out)
	}
	if m["kubectl"] != "v1.37.4" {
		t.Fatalf("kubectl=%v", m["kubectl"])
	}
}

func TestConfigPathHonoursHomeFlag(t *testing.T) {
	h := t.TempDir()
	t.Setenv("DKCTL_HOME", "")
	out, _, code := run(t, "--home", h, "config", "path")
	if code != 0 || !strings.Contains(out, h) {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestBadLogLevel(t *testing.T) {
	_, _, code := run(t, "--log-level", "nope", "version")
	if code != 1 {
		t.Fatalf("code %d", code)
	}
}
