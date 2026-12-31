// SPDX-License-Identifier: MPL-2.0

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/paths"
)

func TestTargetOverlap(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "Folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	tests := map[string]bool{ // whether the target is refused
		folder:                              true,
		filepath.Join(folder, "new", "one"): true,
		dir:                                 true,
		filepath.Join(dir, "Folder2"):       false,
		filepath.Join(dir, "FOLDER", "x"):   paths.IgnoreCase,
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(folder, link); err == nil {
		tests[filepath.Join(link, "backup")] = true
	}
	for target, refused := range tests {
		c := &Config{Target: Target{Path: target}, Folders: []Folder{{Path: folder}}}
		err := c.CheckOverlap()
		if (err != nil) != refused || err != nil && !strings.Contains(err.Error(), folder) {
			t.Errorf("target %s: %v, want refused %v", target, err, refused)
		}
	}
	c := &Config{Target: Target{Host: "example.com", Path: folder}, Folders: []Folder{{Path: folder}}}
	if err := c.CheckOverlap(); err != nil {
		t.Errorf("a path on a server: %v", err)
	}
}

func TestLoadRefusesOverlap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "target: '" + filepath.Join(dir, "docs", "backup") + "'\nfolders: [{path: '" + filepath.Join(dir, "docs") + "'}]\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, t.TempDir()); err == nil || !strings.Contains(err.Error(), "target") {
		t.Errorf("got %v", err)
	}
}

func TestFingerprint(t *testing.T) {
	parse := func(yaml string) string {
		t.Helper()
		c, err := Parse([]byte(yaml), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return c.Fingerprint()
	}
	const target = "target: sftp://u12345@example.com/backup\n"
	home := "folders: [{path: ~/a}]\n"
	first, err := Parse([]byte(target+home), "/home/x")
	if err != nil {
		t.Skip(err) // not a full path on Windows
	}
	same, _ := Parse([]byte("# a comment\n"+home+target), "/home/x")
	other, _ := Parse([]byte(target+"folders: [{path: ~/a}, {path: ~/b}]\n"), "/home/x")
	if first.Fingerprint() != same.Fingerprint() {
		t.Error("the same configuration in other words differs")
	}
	if first.Fingerprint() == other.Fingerprint() {
		t.Error("another folder makes no difference")
	}
	if len(parse(target+home)) != 64 {
		t.Error("not a hash")
	}
}
