// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/runlog"
	"github.com/tn8or/rootcellar/internal/state"
)

func (m *machine) history(a *App) Runs {
	m.t.Helper()
	h, err := a.History(m.t.Context())
	if err != nil {
		m.t.Fatal(err)
	}
	return h
}

func TestHistory(t *testing.T) {
	m := newMachine(t)
	ended := time.Now().Add(-time.Hour)
	locked := filepath.Join(m.folder, "locked")
	m.setFolder(state.FolderState{LastSuccess: ended.Add(-time.Minute), LastAttempt: ended, NoSuccessSince: ended, Unreadable: 3,
		FailingFiles: map[string]time.Time{locked: ended}})
	a := m.app()

	// From before there was a history, only the newest is known.
	h := m.history(a)
	if h.Keep != 100 || len(h.Runs) != 1 {
		t.Fatalf("without a history: %+v", h)
	}
	if r := h.Runs[0]; r.ID != 0 || r.Folder != m.folder || r.Ended-r.Began != 60000 || r.New != -1 || r.Changed != -1 || r.Added != "" || r.Unread != 3 || r.Code != "" {
		t.Errorf("from the state: %+v", r)
	}
	d, err := a.HistoryOf(t.Context(), 0, m.folder)
	if want := (RunDetails{Unread: []RunUnread{{"", []string{locked}}}, NotListed: 2}); err != nil || !reflect.DeepEqual(d, want) {
		t.Errorf("%+v, %v", d, err)
	}

	add := func(at time.Time, result restic.BackupResult, err error) {
		t.Helper()
		if err := runlog.Add(m.dir.History(), runlog.NewRun(m.folder, at, at.Add(time.Second), result, err), 9); err != nil {
			t.Fatal(err)
		}
	}
	offline := &restic.Error{Kind: restic.Offline, ExitCode: 1, Message: "no route"}
	add(ended.Add(time.Minute), restic.BackupResult{}, offline)
	add(ended.Add(2*time.Minute), restic.BackupResult{}, offline)
	// The newest good one is still not in it.
	if h := m.history(a); len(h.Runs) != 2 || h.Runs[0].Tries != 2 || h.Runs[0].Code != "offline" || h.Runs[0].Title != "The backup storage cannot be reached" || h.Runs[1].ID != 0 {
		t.Errorf("after failures: %+v", h)
	}
	add(ended.Add(3*time.Minute), restic.BackupResult{FilesNew: 2, FilesChanged: 1, BytesAdded: 3e6, Unreadable: []restic.FileError{{Path: locked, Message: "open " + locked + ": denied"}}}, nil)
	add(ended.Add(4*time.Minute), restic.BackupResult{}, &restic.Error{Kind: restic.Unknown, ExitCode: 1, Message: "odd"})
	h = m.history(a)
	if len(h.Runs) != 3 || h.Runs[2].Code != "offline" {
		t.Fatalf("with a good one: %+v", h)
	}
	if r := h.Runs[1]; r.New != 2 || r.Changed != 1 || r.Added != "3.0 MB" || r.Unread != 1 {
		t.Errorf("the good one: %+v", r)
	}
	if title := h.Runs[0].Title; strings.Contains(title, m.folder) || !strings.Contains(title, `"docs"`) {
		t.Errorf("a headline with little room: %s", title)
	}
	d, err = a.HistoryOf(t.Context(), h.Runs[1].ID, m.folder)
	if want := (RunDetails{Unread: []RunUnread{{"denied", []string{locked}}}}); err != nil || !reflect.DeepEqual(d, want) {
		t.Errorf("%+v, %v", d, err)
	}
	if d, err = a.HistoryOf(t.Context(), h.Runs[0].ID, m.folder); err != nil || !strings.Contains(d.Error, "odd") {
		t.Errorf("%+v, %v", d, err)
	}
	// A version before this one remembered the words of macOS.
	add(ended.Add(5*time.Minute), restic.BackupResult{FilesNew: 1, Unreadable: []restic.FileError{{Path: locked, Message: "open " + locked + ": resource deadlock avoided"}}}, nil)
	d, err = a.HistoryOf(t.Context(), m.history(a).Runs[0].ID, m.folder)
	if want := (RunDetails{Unread: []RunUnread{{"only in the cloud, and not fetched to this computer", []string{locked}}}}); err != nil || !reflect.DeepEqual(d, want) {
		t.Errorf("%+v, %v", d, err)
	}
	gone := (*AppError)(nil)
	if _, err := a.HistoryOf(t.Context(), 99, m.folder); !errors.As(err, &gone) || gone.Code != "not-there" {
		t.Errorf("one that is gone: %v", err)
	}
}

// What a backup leaves in the history, as the background job makes it.
func TestBackupsAreRemembered(t *testing.T) {
	m := newMachine(t)
	s, err := (&call{Program: m.program, ctx: t.Context(), dir: m.dir}).loadSetUp()
	if err != nil {
		t.Fatal(err)
	}
	e := s.engine(nil)
	now := time.Now()
	e.Remember(s.cfg.Folders[0], now.Add(-time.Hour), now, restic.BackupResult{FilesNew: 7}, nil)
	if h := m.history(m.app()); len(h.Runs) != 1 || h.Runs[0].New != 7 {
		t.Errorf("%+v", h)
	}
	s.cfg.History = 0
	e.Remember(s.cfg.Folders[0], now, now, restic.BackupResult{FilesNew: 8}, nil)
	if h := m.history(m.app()); len(h.Runs) != 0 {
		t.Errorf("turned off: %+v", h)
	}
}
