// SPDX-License-Identifier: MPL-2.0

package service

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExchange(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, folder := range []string{a, b} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "name"), []byte(filepath.Base(folder)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := exchange(a, b); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]string{a: "b", b: "a"} {
		if got, err := os.ReadFile(filepath.Join(folder, "name")); err != nil || string(got) != want {
			t.Errorf("%s has %q, %v", folder, got, err)
		}
	}
	if err := exchange(a, filepath.Join(dir, "none")); err == nil {
		t.Error("it swapped with nothing")
	}
}
