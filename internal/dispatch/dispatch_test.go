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
		{[]string{"dkctl"}, Result{Mode: ModeDkctl, Args: []string{}}},
		{[]string{"kubectl-foo", "x"}, Result{Mode: ModeDkctl, Args: []string{"x"}}},
	}
	for _, c := range cases {
		if got := Resolve(c.argv); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Resolve(%q)=%+v want %+v", c.argv, got, c.want)
		}
	}
}
