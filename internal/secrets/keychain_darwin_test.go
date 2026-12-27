// SPDX-License-Identifier: MPL-2.0

package secrets

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	secret := unmistakable()
	err := s.Set(RepoKey, secret)
	if err == nil {
		t.Fatal("no error")
	}
	for _, form := range []string{secret, encode(secret)} {
		if strings.Contains(err.Error(), form) {
			t.Errorf("the error holds the secret: %v", err)
		}
	}
}

// A locked keychain may show a prompt that nobody answers.
func TestTimeout(t *testing.T) {
	script := filepath.Join(t.TempDir(), "security")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldTool, oldTimeout := securityTool, securityTimeout
	t.Cleanup(func() { securityTool, securityTimeout = oldTool, oldTimeout })
	securityTool, securityTimeout = script, 200*time.Millisecond

	s := keychain{}
	_, getErr := s.Get(RepoKey)
	for name, err := range map[string]error{
		"Get": getErr, "Set": s.Set(RepoKey, "x"), "Delete": s.Delete(RepoKey),
	} {
		if err == nil || !strings.Contains(err.Error(), "keychain may be locked") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestInFolderUsesNoKeychain(t *testing.T) {
	old := securityTool
	t.Cleanup(func() { securityTool = old })
	securityTool = filepath.Join(t.TempDir(), "missing")

	s := InFolder(t.TempDir())
	set(t, s, RepoKey, "secret")
	want(t, s, RepoKey, "secret")
	if err := s.Delete(RepoKey); err != nil {
		t.Error(err)
	}
}
