// SPDX-License-Identifier: MPL-2.0

package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolve(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err) // Windows only lets some users do it
	}
	for in, want := range map[string]string{
		filepath.Join(link, "sub"):              filepath.Join(real, "sub"),
		filepath.Join(link, "not", "there yet"): filepath.Join(real, "not", "there yet"),
		link:                                    real,
		filepath.Join(dir, "nothing"):           filepath.Join(dir, "nothing"),
	} {
		if got := Resolve(in); got != want {
			t.Errorf("Resolve(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRel(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		path, want string
		inside     bool
	}{
		{dir, ".", true},
		{filepath.Join(dir, "a", "b"), filepath.Join("a", "b"), true},
		{filepath.Join(dir, "..a"), "..a", true},
		{filepath.Dir(dir), "", false},
		{dir + "x", "", false},
	} {
		if got, inside := Rel(dir, tc.path); got != tc.want || inside != tc.inside {
			t.Errorf("Rel(%q, %q) = %q, %v", dir, tc.path, got, inside)
		}
	}
	upper := filepath.Join(filepath.Dir(dir), "ABC", "File")
	lower := filepath.Join(filepath.Dir(dir), "abc")
	if got, inside := Rel(lower, upper); inside != IgnoreCase || inside && got != "File" {
		t.Errorf("other case: %q, %v", got, inside)
	}
}
