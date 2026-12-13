// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ideyedi/dkctl/internal/home"
)

// complete runs `dkctl __complete args...` and returns the candidates and
// the directive line.
func complete(t *testing.T, args ...string) ([]string, string) {
	t.Helper()
	out, _, code := run(t, append([]string{"__complete"}, args...)...)
	if code != 0 {
		t.Fatalf("%q: code %d", args, code)
	}
	var cands []string
	directive := ""
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.HasPrefix(l, ":") {
			directive = l
			continue
		}
		cands = append(cands, strings.SplitN(l, "\t", 2)[0])
	}
	return cands, directive
}

func TestFlagValueCompletion(t *testing.T) {
	h := isolateHomes(t)
	data, err := os.ReadFile(filepath.Join("..", "..", "test", "testdata", "kubeconfig", "dkctl-sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home.Paths{Root: h}.Kubeconfig(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	noFile := ":4" // cobra.ShellCompDirectiveNoFileComp
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"--log-level", ""}, []string{"error", "warn", "info", "debug"}},
		{[]string{"env", "--shell", ""}, []string{"bash", "zsh", "fish", "powershell"}},
		{[]string{"clusters", "-o", ""}, []string{"table", "json"}},
		{[]string{"version", "-o", ""}, []string{"text", "json"}},
		{[]string{"auth", "whoami", "--context", ""}, []string{"demo-ro", "demo-rw"}},
		// No synced standard: no names, but no file fallback either.
		{[]string{"cache", "clear", "--cluster", ""}, nil},
	} {
		got, dir := complete(t, c.args...)
		if strings.Join(got, ",") != strings.Join(c.want, ",") || dir != noFile {
			t.Errorf("%q: got %q %s, want %q %s", c.args, got, dir, c.want, noFile)
		}
	}
	if _, dir := complete(t, "--home", ""); dir != ":16" { // ShellCompDirectiveFilterDirs
		t.Errorf("--home directive %s", dir)
	}
}

func TestFindCommand(t *testing.T) {
	root := NewRootCommand(&App{})
	if c := findCommand(root, "auth", "whoami"); c == nil || c.CommandPath() != "dkctl auth whoami" {
		t.Fatalf("got %v", c)
	}
	if findCommand(root) != root || findCommand(root, "nope") != nil || findCommand(root, "auth", "nope") != nil {
		t.Fatal("unexpected lookup result")
	}
}
