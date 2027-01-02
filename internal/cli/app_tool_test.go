// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestToolBeside(t *testing.T) {
	exe := ""
	if onWindows {
		exe = ".exe"
	}
	system := "-" + runtime.GOOS + "-" + runtime.GOARCH
	downloaded, short := "rootcellar"+system+exe, "rootcellar"+exe
	for _, c := range []struct {
		app   string
		there []string
		want  string
	}{
		{"rootcellar-app" + exe, []string{short}, short},
		{"rootcellar-app" + exe, []string{short, downloaded}, short},
		{"rootcellar-app" + system + exe, []string{downloaded}, downloaded},
		{"rootcellar-app" + system + exe, []string{short}, short},
		{"rootcellar-app" + system + exe, []string{short, downloaded}, downloaded}, // short may be another one
		{"Backups" + exe, []string{short}, short},
		{"rootcellar" + exe, nil, ""}, // never the app itself
		{"rootcellar-app" + exe, []string{"rootcellar-other" + exe}, ""},
	} {
		dir := t.TempDir()
		for _, name := range append(c.there, c.app) {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		want := c.want
		if want != "" {
			want = filepath.Join(dir, want)
		}
		if got := toolBeside(filepath.Join(dir, c.app)); got != want {
			t.Errorf("beside %s, with %q: %q, want %q", c.app, c.there, got, want)
		}
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, short), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := toolBeside(filepath.Join(dir, "rootcellar-app"+exe)); got != "" {
		t.Errorf("a folder is taken for the program: %q", got)
	}
}

func TestToolIsTheProgramWithTheWindow(t *testing.T) {
	own, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if got := NewApp(Program{WithWindow: true}, "").tool; got != own {
		t.Errorf("%q, want %q", got, own)
	}
	if got := NewApp(Program{}, "").tool; got == own {
		t.Error("the window alone is taken for the command")
	}
}
