// SPDX-License-Identifier: MPL-2.0

package main

import (
	"runtime"
	"testing"
)

func TestHosted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows tells it in another way")
	}
	for value, want := range map[string]bool{"1": true, "": false} {
		t.Setenv("ROOTCELLAR_HOSTED", value)
		if got := newProgram().Hosted; got != want {
			t.Errorf("%q: %t", value, got)
		}
	}
}
