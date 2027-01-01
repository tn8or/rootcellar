// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/state"
)

func TestVersionText(t *testing.T) {
	const old = "\nVersion of this command, which is another: v2"
	for _, tc := range []struct {
		holder  datadir.HeldError
		running bool
		want    string
	}{
		{datadir.HeldError{}, false, "Version: v2"},
		{datadir.HeldError{Hosted: true, Version: "v2"}, true, "Version: v2"},
		{datadir.HeldError{Hosted: true, Version: "v1"}, true, "Version that runs in the background: v1" + old},
		{datadir.HeldError{}, true, "Version of this command: v2\nRootcellar is starting in the window, and has not told its version yet."},
		{datadir.HeldError{Config: "abc"}, true, "Version that runs in the window: not known, as it is from before this was told" + old},
	} {
		if got := versionText("v2", tc.holder, tc.running); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestLastBackupText(t *testing.T) {
	now := time.Date(2027, 1, 1, 11, 29, 0, 0, time.Local)
	began := now.Add(-27 * time.Minute)
	for name, tc := range map[string]struct {
		began, done time.Time
		want        string
	}{
		"never":      {done: now, want: "  Last backup: never"},
		"long":       {began, began.Add(23 * time.Minute), "  Last backup: done 1 January 2027 at 11:25 (4 minutes ago)\n  It began 1 January 2027 at 11:02, and took 23 minutes"},
		"short":      {began, began.Add(9 * time.Second), "  Last backup: done 1 January 2027 at 11:02 (26 minutes ago)\n  It began 1 January 2027 at 11:02, and took less than a minute"},
		"clock back": {began, began.Add(-time.Hour), "  Last backup: 1 January 2027 at 11:02 (27 minutes ago)"},
	} {
		if got := lastBackupText(state.FolderState{LastSuccess: tc.began, NoSuccessSince: tc.done}, now); got != tc.want {
			t.Errorf("%s: got\n%s\nwant\n%s", name, got, tc.want)
		}
	}
}
