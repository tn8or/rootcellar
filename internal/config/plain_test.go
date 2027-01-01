// SPDX-License-Identifier: MPL-2.0

package config

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Each suggested rule is told in plain words, and one that the person has written is shown
// as it is. So nothing is left out in secret.
func TestPlainExcludes(t *testing.T) {
	home := filepath.Join(t.TempDir(), "anna")
	for _, system := range []string{"darwin", "windows", "linux"} {
		cfg, err := Parse([]byte("target: sftp://u12345@example.com/backup\nfolders: [{path: ~}]\n"+SuggestedExcludes(system)+"  - '*.iso'\n  - '~/Movies'\n"), home)
		if err != nil {
			t.Fatal(err)
		}
		plain, others := PlainExcludes(system, home, cfg.Exclude)
		if want := []string{"*.iso", filepath.Join(home, "Movies")}; !slices.Equal(others, want) {
			t.Errorf("%s: as they are %q, want %q", system, others, want)
		}
		if len(plain) != len(groupsFor(system)) {
			t.Errorf("%s: %q", system, plain)
		}
		for _, text := range plain {
			if text == "" || strings.HasSuffix(text, ".") || strings.Contains(text, "~") {
				t.Errorf("%s: %q is no plain item of a list", system, text)
			}
		}
	}
	plain, others := PlainExcludes("darwin", home, []string{filepath.Join(home, ".Trash"), "x"})
	if len(plain) != 1 || !strings.Contains(plain[0], "trash") || !slices.Equal(others, []string{"x"}) {
		t.Errorf("one rule: %q, %q", plain, others)
	}
	if plain, others := PlainExcludes("darwin", home, nil); len(plain)+len(others) != 0 {
		t.Errorf("no rules: %q, %q", plain, others)
	}
}
