// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

package dispatch

import (
	"reflect"
	"testing"
)

func TestIsKubectlName(t *testing.T) {
	cases := map[string]bool{
		"kubectl":          true,
		"kubectl.exe":      true,
		"KUBECTL.EXE":      true,
		"/usr/bin/kubectl": true,
		"dkctl":            false,
		"kubectl-foo":      false,
		"/usr/bin/dkctl":   false,
		"kubectl.sh":       false,
	}
	for in, want := range cases {
		if got := IsKubectlName(in); got != want {
			t.Errorf("IsKubectlName(%q)=%v want %v", in, got, want)
		}
	}
}

func TestResolve(t *testing.T) {
	cases := []struct {
		argv []string
		want Result
	}{
		{[]string{"kubectl", "get", "po"}, Result{Mode: ModeKubectl, Args: []string{"get", "po"}, ViaArgv0: true}},
		{[]string{"/x/dkctl", "kubectl", "get", "po"}, Result{Mode: ModeKubectl, Args: []string{"get", "po"}}},
		{[]string{"dkctl", "kubectl"}, Result{Mode: ModeKubectl, Args: []string{}}},
		{[]string{"dkctl", "__complete", "kubectl", "get", "po"}, Result{Mode: ModeKubectl, Args: []string{"__complete", "get", "po"}}},
		{[]string{"dkctl", "__completeNoDesc", "kubectl", ""}, Result{Mode: ModeKubectl, Args: []string{"__completeNoDesc", ""}}},
		{[]string{"dkctl", "__complete", "tui"}, Result{Mode: ModeDkctl, Args: []string{"__complete", "tui"}}},
		{[]string{"dkctl", "--home", "x", "kubectl", "get"}, Result{Mode: ModeDkctl, Args: []string{"--home", "x", "kubectl", "get"}}},
		// Completion after dkctl global flags (spec 5.1) is delegated too,
		// carrying the --home value.
		{[]string{"dkctl", "__complete", "--home", "/h", "kubectl", "get", "po"}, Result{Mode: ModeKubectl, Args: []string{"__complete", "get", "po"}, Home: "/h"}},
		{[]string{"dkctl", "__complete", "--home=/h", "kubectl", "ge"}, Result{Mode: ModeKubectl, Args: []string{"__complete", "ge"}, Home: "/h"}},
		{[]string{"dkctl", "__completeNoDesc", "--log-level", "debug", "kubectl", "ge"}, Result{Mode: ModeKubectl, Args: []string{"__completeNoDesc", "ge"}}},
		{[]string{"dkctl", "__complete", "--log-level=debug", "--home", "/a", "--home=/b", "kubectl", ""}, Result{Mode: ModeKubectl, Args: []string{"__complete", ""}, Home: "/b"}},
		// dkctl completes the flag values and anything not followed by kubectl.
		{[]string{"dkctl", "__complete", "--home", ""}, Result{Mode: ModeDkctl, Args: []string{"__complete", "--home", ""}}},
		{[]string{"dkctl", "__complete", "--home", "kubectl"}, Result{Mode: ModeDkctl, Args: []string{"__complete", "--home", "kubectl"}}},
		{[]string{"dkctl", "__complete", "--home=", "kubectl", "x"}, Result{Mode: ModeDkctl, Args: []string{"__complete", "--home=", "kubectl", "x"}}},
		{[]string{"dkctl", "__complete", "--log-level", "", "kubectl", "x"}, Result{Mode: ModeDkctl, Args: []string{"__complete", "--log-level", "", "kubectl", "x"}}},
		{[]string{"dkctl", "__complete", "--home", "/h", "tui", ""}, Result{Mode: ModeDkctl, Args: []string{"__complete", "--home", "/h", "tui", ""}}},
		{[]string{"dkctl", "__complete", "--verbose", "kubectl", "x"}, Result{Mode: ModeDkctl, Args: []string{"__complete", "--verbose", "kubectl", "x"}}},
		{[]string{"dkctl"}, Result{Mode: ModeDkctl, Args: []string{}}},
		{[]string{"kubectl-foo", "x"}, Result{Mode: ModeDkctl, Args: []string{"x"}}},
	}
	for _, c := range cases {
		if got := Resolve(c.argv); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Resolve(%q)=%+v want %+v", c.argv, got, c.want)
		}
	}
}
