// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
)

func TestRemember(t *testing.T) {
	b := newBench(t, every4h("/a"))
	b.repo.unreadable = []restic.FileError{{Path: "/a/x"}}
	b.repo.during = func(string) { b.now = b.now.Add(time.Hour) }
	type run struct {
		took   time.Duration
		unread int
		kind   restic.Kind
	}
	var runs []run
	b.Remember = func(f config.Folder, began, ended time.Time, result restic.BackupResult, err error) {
		if f.Path != "/a" || !began.Equal(start) {
			t.Errorf("%s began %s", f.Path, began)
		}
		runs = append(runs, run{ended.Sub(began), len(result.Unreadable), restic.KindOf(err)})
	}
	backUp := func(ctx context.Context) {
		b.now = start
		if err := b.BackUp(ctx, b.Cfg.Folders); err != nil {
			t.Error(err)
		}
	}
	backUp(t.Context())
	b.repo.errs["backup /a"] = failure(restic.Offline)
	backUp(t.Context())
	// One that Rootcellar stops itself, as when the computer is turned off, goes on later.
	ctx, stop := context.WithCancel(t.Context())
	b.repo.during = func(string) { stop() }
	backUp(ctx)
	if len(runs) != 2 || runs[0] != (run{time.Hour, 1, restic.Unknown}) || runs[1] != (run{time.Hour, 0, restic.Offline}) {
		t.Errorf("%+v", runs)
	}
}
