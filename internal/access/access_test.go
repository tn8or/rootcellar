// SPDX-License-Identifier: MPL-2.0

package access

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tn8or/rootcellar/internal/config"
)

// newHome makes a home folder with these folders, and looks in Safari and Mail.
func newHome(t *testing.T, folders ...string) string {
	home, was := t.TempDir(), Probes
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	Probes = []string{"Library/Safari", "Library/Mail"}
	t.Cleanup(func() { Probes = was })
	for _, name := range folders {
		if err := os.MkdirAll(filepath.Join(home, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// lockOut takes away the right to read a folder.
func lockOut(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o700) })
	if _, err := os.ReadDir(path); err == nil {
		t.Skip("root, and everybody on Windows, can read it")
	}
}

func backingUp(folders ...string) *config.Config {
	c := &config.Config{}
	for _, f := range folders {
		c.Folders = append(c.Folders, config.Folder{Path: f})
	}
	return c
}

func TestRefused(t *testing.T) {
	home := newHome(t, "Library/Safari", "Library/Mail", "Documents")
	mail := filepath.Join(home, "Library", "Mail")
	if path, refused := Refused(backingUp(home)); refused {
		t.Errorf("%s is refused before it is locked", path)
	}
	lockOut(t, mail)
	for name, tc := range map[string]struct {
		cfg  *config.Config
		want bool
	}{
		"the home folder": {backingUp(filepath.Join(home, "Documents"), home), true},
		"itself":          {backingUp(mail), true},
		"another folder":  {backingUp(filepath.Join(home, "Documents")), false},
		"a folder in it":  {backingUp(filepath.Join(mail, "V10")), false},
	} {
		path, refused := Refused(tc.cfg)
		if refused != tc.want || refused && path != mail {
			t.Errorf("%s: %q, %v", name, path, refused)
		}
	}
}

// This does not need a folder that is refused, so that it is also tested as root.
func TestBackedUp(t *testing.T) {
	home := newHome(t, "Library/Mail")
	mail := filepath.Join(home, "Library", "Mail")
	for name, tc := range map[string]struct {
		rules []string
		want  bool
	}{
		"no rules":        {nil, true},
		"itself":          {[]string{mail}, false},
		"one above it":    {[]string{"*.tmp", filepath.Join(home, "Library")}, false},
		"a folder in it":  {[]string{filepath.Join(mail, "V10")}, true},
		"one beside it":   {[]string{filepath.Join(home, "Library", "Mai")}, true},
		"a rule for name": {[]string{"node_modules"}, true},
	} {
		everywhere := backingUp(home)
		everywhere.Exclude = tc.rules
		here := backingUp(home)
		here.Folders[0].Exclude = tc.rules
		if backedUp(everywhere, mail) != tc.want || backedUp(here, mail) != tc.want {
			t.Errorf("%s: want %v", name, tc.want)
		}
	}
	// The rule of one folder says nothing about another one with the same files.
	both := backingUp(home, filepath.Join(home, "Library"))
	both.Folders[0].Exclude = []string{mail}
	if !backedUp(both, mail) {
		t.Error("left out by the rule of another folder")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(home, link); err != nil {
		t.Skip(err) // Windows without the rights
	}
	if !backedUp(backingUp(link), mail) {
		t.Error("not found through a link")
	}
}

func TestMissingTellsNothing(t *testing.T) {
	home := newHome(t)
	if path, refused := Refused(backingUp(home)); refused {
		t.Errorf("%s is refused, but not there", path)
	}
}

func TestProbesAreForMacOS(t *testing.T) {
	if got, want := len(Probes) == 3, runtime.GOOS == "darwin"; got != want {
		t.Errorf("probes %q", Probes)
	}
}
