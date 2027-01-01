// SPDX-License-Identifier: MPL-2.0

package service

import (
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	const older, later = "v0.0.0-20261231103000-ffffffffffff", "v0.0.0-20270101103000-000000000000"
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"0.1.42", "0.1.41", true}, {"0.1.100", "0.1.42", true}, {"0.1.42", "0.1.42", false}, {"0.1.41", "0.1.42", false},
		{"0.2", "0.1.99", true}, {"v0.1.43", "0.1.42", true},
		{later, older, true}, {older, later, false}, {later + "+dirty", older, true}, {later, later, false},
		{"v0.1.5-0.20270101103000-000000000000", later, true},
		{"", "0.1.42", false}, {"0.1.42", "", false}, {"new", "0.1.42", false}, {"0.1.42", "new", false}, {"", "", false},
		{"0.1.42", later, false}, {later, "0.1.42", false}, {"99999999999999999999999", "0.1", false},
	} {
		if got := newer(tc.a, tc.b); got != tc.want {
			t.Errorf("%q is newer than %q: %v", tc.a, tc.b, got)
		}
	}
}

func TestVersionInWords(t *testing.T) {
	for version, want := range map[string]string{"0.1.42": "version 0.1.42", "v0.1.42": "version 0.1.42", "": "", "odd": "odd"} {
		if got := VersionInWords(version); got != want {
			t.Errorf("%q: %q", version, got)
		}
	}
	at := time.Date(2027, time.January, 1, 10, 30, 0, 0, time.UTC).Local().Format("2 January 2006 at 15:04")
	if got := VersionInWords("v0.0.0-20270101103000-000000000000"); got != "the version of "+at {
		t.Errorf("%q", got)
	}
}
