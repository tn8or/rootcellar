// SPDX-License-Identifier: MPL-2.0

package secrets

import (
	"crypto/rand"
	"errors"
	"strings"
	"testing"
)

func want(t *testing.T, s Store, name, value string) {
	t.Helper()
	if got, err := s.Get(name); err != nil || got != value {
		t.Errorf("Get(%q) = %q, %v, want %q", name, got, err, value)
	}
}

func set(t *testing.T, s Store, name, value string) {
	t.Helper()
	if err := s.Set(name, value); err != nil {
		t.Fatal(err)
	}
}

// unmistakable returns a value that no message holds by chance.
func unmistakable() string { return rand.Text() }

func TestStoreRoundTrip(t *testing.T) {
	t.Run("default", func(t *testing.T) { testRoundTrip(t, testStore(t)) })
	t.Run("in folder", func(t *testing.T) { testRoundTrip(t, InFolder(t.TempDir())) })
}

func testRoundTrip(t *testing.T, s Store) {
	if _, err := s.Get(RepoKey); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get before Set: %v, want ErrNotFound", err)
	}
	for _, value := range []string{
		"simple",
		"-w with 'single' and \"double\" quotes, \\ and \\\\",
		"  spaces around, æøå 🗝 and\na second line\n",
		"636865657365", // looks like the hex that some tools print
		strings.Repeat("long ", 400),
	} {
		set(t, s, RepoKey, value)
		want(t, s, RepoKey, value)
	}

	set(t, s, SMTPPassword, "other")
	set(t, s, RepoKey, "last")
	want(t, s, SMTPPassword, "other")
	want(t, s, RepoKey, "last")

	// Deleting what is not there is not an error.
	for range 2 {
		if err := s.Delete(RepoKey); err != nil {
			t.Errorf("Delete: %v", err)
		}
	}
	if _, err := s.Get(RepoKey); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Delete: %v, want ErrNotFound", err)
	}
	want(t, s, SMTPPassword, "other")
}
