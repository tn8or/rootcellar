// SPDX-License-Identifier: MPL-2.0

package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/paths"
)

func TestPathsWithoutTilde(t *testing.T) {
	dir := t.TempDir()
	home, other := filepath.Join(dir, "anna"), filepath.Join(dir, "annabel")
	text := `target: 'HOME/disk/backup'
exclude: [node_modules, "~/a", 'HOME/*.tmp', 'OTHER/b']
folders:
  - path: ~
  - path: ~/Documents
    exclude:
      - "*.tmp"
      - 'HOME/Documents/old [1]' # a comment
  - path: 'OTHER/Documents'
  - path: &pictures 'HOME/My pictures'
  - path: 'HOME'
`
	text = strings.NewReplacer("HOME", home, "OTHER", other).Replace(text)
	want := []PathWithoutTilde{{1, "~/disk/backup"}, {2, "~/*.tmp"}, {8, "~/Documents/old [1]"}, {10, "~/My pictures"}, {11, "~/"}}
	got, err := PathsWithoutTilde([]byte(text), home)
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %+v, %v, want %+v", got, err, want)
	}

	server := "target: sftp://u12345@example.com/backup\nfolders: [{path: '" + strings.ToUpper(home) + "/a'}]\n"
	want = nil
	if paths.IgnoreCase {
		want = []PathWithoutTilde{{2, "~/a"}}
	}
	if got, err := PathsWithoutTilde([]byte(server), home); err != nil || !slices.Equal(got, want) {
		t.Errorf("in upper case: got %+v, %v, want %+v", got, err, want)
	}
	// What the text of the advice says must mean the same as before.
	for given, home := range map[string]string{"~/": home, "~/a b": filepath.Join(home, "a b")} {
		if c, err := Parse([]byte("target: sftp://u12345@example.com/x\nfolders: [{path: '"+given+"'}]\n"), filepath.Join(dir, "anna")); err != nil || c.Folders[0].Path != home {
			t.Errorf("%s: %+v, %v", given, c, err)
		}
	}
}

func TestPathsWithoutTildeThroughLink(t *testing.T) {
	dir := t.TempDir()
	home, link := filepath.Join(dir, "anna"), filepath.Join(dir, "link")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, link); err != nil {
		t.Skip(err)
	}
	text := func(folder string) []byte {
		return []byte("target: sftp://u12345@example.com/x\nfolders: [{path: '" + folder + "/a'}]\n")
	}
	want := []PathWithoutTilde{{2, "~/a"}}
	for _, tt := range []struct{ folder, home string }{{link, home}, {home, link}} {
		if got, err := PathsWithoutTilde(text(tt.folder), tt.home); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s with the home folder %s: %+v, %v", tt.folder, tt.home, got, err)
		}
	}
}

func TestWithTilde(t *testing.T) {
	home := filepath.Join(t.TempDir(), "anna")
	other := filepath.Join(t.TempDir(), "other")
	for path, want := range map[string]string{home: "~", filepath.Join(home, "My files", "a"): "~/My files/a", other: other, home + "bel": home + "bel"} {
		if got := WithTilde(path, home); got != want {
			t.Errorf("%s: %s", path, got)
		}
	}
}

func TestAboutRule(t *testing.T) {
	home := t.TempDir()
	for rule, want := range map[string]string{
		"node_modules": "What tools for developers can fetch or make again.", "~/Library/Caches": "Caches. Programs fill them again.",
		filepath.Join(home, "Library", "Caches"):          "Caches. Programs fill them again.",
		"~/Library/Containers/com.docker.docker/Data/vms": "Everything in Docker, also its volumes. Remove this if they hold data of yours.", "*.iso": "", "Caches": "",
	} {
		if got := AboutRule("darwin", home, rule); got != want {
			t.Errorf("%s: %q", rule, got)
		}
	}
}

func TestCheckRule(t *testing.T) {
	for rule, wrong := range map[string]string{"*.iso": "", "!a": "must not start", "[a": "not a valid pattern", "~/[a": "not a valid pattern"} {
		if err := CheckRule(rule); (err == nil) != (wrong == "") || err != nil && !strings.Contains(err.Error(), wrong) {
			t.Errorf("%s: %v", rule, err)
		}
	}
}
