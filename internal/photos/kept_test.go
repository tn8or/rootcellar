// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/tn8or/rootcellar/internal/restic"
)

type keeper struct {
	Repo
	err error
}

func (k keeper) RemoveSnapshot(context.Context, string) error { return k.err }

// A rule of the storage against deletion does not stop the backup of the photos.
func TestRuleKeepsBadSnapshot(t *testing.T) {
	other := errors.New("no")
	for _, tc := range []struct{ removing, want error }{
		{&restic.Error{Kind: restic.KeptByTarget}, nil},
		{other, other},
	} {
		r := &run{Library: &Library{Dir: t.TempDir()}, repo: keeper{err: tc.removing}, j: &journal{Bad: []string{"one", "two"}}}
		if err := r.removeBad(t.Context()); err != tc.want {
			t.Errorf("got %v, want %v", err, tc.want)
		}
		if !slices.Equal(r.j.Bad, []string{"one", "two"}) { // it is tried again
			t.Errorf("left: %v", r.j.Bad)
		}
	}
}
