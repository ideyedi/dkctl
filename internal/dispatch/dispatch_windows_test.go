// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

//go:build windows

package dispatch

import "testing"

func TestIsKubectlNameWindowsPaths(t *testing.T) {
	for _, in := range []string{`.\kubectl.exe`, `C:\x\kubectl.exe`, `C:\x\KubeCtl.EXE`} {
		if !IsKubectlName(in) {
			t.Errorf("IsKubectlName(%q)=false", in)
		}
	}
	if IsKubectlName(`C:\x\dkctl.exe`) {
		t.Error("dkctl.exe detected as kubectl")
	}
}
