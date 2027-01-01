// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tc-hib/winres"
)

func TestNumbers(t *testing.T) {
	for text, want := range map[string][4]uint16{"0.1.42": {0, 1, 42, 0}, "1": {1}, "1.2.3.65535": {1, 2, 3, 65535}} {
		if got, err := numbers(text); err != nil || got != want {
			t.Errorf("%q: %v, %v", text, got, err)
		}
	}
	for _, text := range []string{"", "0.1.x", "1.2.3.4.5", "1.65536", "1..2", "-1"} {
		if got, err := numbers(text); err == nil {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestWrite(t *testing.T) {
	out := filepath.Join(t.TempDir(), "rsrc.syso")
	if err := write("0.1.42", "../../../assets/icon/rootcellar.ico", out); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(out); err != nil || info.Size() < 10_000 {
		t.Errorf("%v, %v", info, err)
	}
	if iconID != winres.ID(3) {
		t.Error("Wails looks for the icon under 3")
	}
}
