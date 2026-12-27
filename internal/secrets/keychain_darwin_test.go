// SPDX-License-Identifier: MPL-2.0

package secrets

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// testStore uses a keychain of its own, never the user's.
func testStore(t *testing.T) Store {
	t.Helper()
	// The name needs quoting in a command to security.
	path := filepath.Join(t.TempDir(), "it's a test.keychain-db")
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(securityTool, args...).CombinedOutput(); err != nil {
			t.Fatalf("security %s: %v\n%s", args[0], err, out)
		}
	}
	run("create-keychain", "-p", "test", path)
	t.Cleanup(func() { run("delete-keychain", path) })
	run("set-keychain-settings", path) // never locks itself
	run("unlock-keychain", "-p", "test", path)
	return keychain{path: path}
}

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{
		`plain`:      `"plain"`,
		``:           `""`,
		`it's a "x"`: `"it's a \"x\""`,
		`back\slash`: `"back\\slash"`,
	} {
		if got := quote(in); got != want {
			t.Errorf("quote(%s) = %s, want %s", in, got, want)
		}
	}
}

// security would cut a longer line and run the rest as another command.
func TestTooLongValue(t *testing.T) {
	s := testStore(t)
	set(t, s, RepoKey, "old")
	err := s.Set(RepoKey, strings.Repeat("secret", 1000))
	if err == nil {
		t.Fatal("no error")
	}
	if len(err.Error()) > 200 {
		t.Errorf("the error may hold the secret: %v", err)
	}
	want(t, s, RepoKey, "old")
}

func TestErrorHoldsNoSecret(t *testing.T) {
	s := keychain{path: filepath.Join(t.TempDir(), "missing.keychain-db")}
	err := s.Set(RepoKey, "secret")
	if err == nil {
		t.Fatal("no error")
	}
	for _, secret := range []string{"secret", encode("secret")} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the error holds the secret: %v", err)
		}
	}
}
