// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/restic"
)

// withSnapshot makes a know a snapshot, as after Snapshots.
func withSnapshot(a *App, s restic.Snapshot) *App {
	a.history.snapshots = map[string]restic.Snapshot{s.ID: s}
	return a
}

func TestNewPlace(t *testing.T) {
	made := time.Date(2026, 12, 30, 18, 13, 0, 0, time.Local)
	a := withSnapshot(newMachine(t).app(), restic.Snapshot{ID: "one", Time: made})
	dir := t.TempDir()
	want := func(name string) {
		t.Helper()
		if got, err := a.NewPlace("one", dir); err != nil || got != filepath.Join(dir, name) {
			t.Errorf("%q, %v, want %q", got, err, name)
		}
	}
	want("Files from 30 December 2026")
	if _, err := os.Stat(filepath.Join(dir, "Files from 30 December 2026")); err == nil {
		t.Error("it made the folder")
	}
	if err := os.Mkdir(filepath.Join(dir, "Files from 30 December 2026"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Files from 30 December 2026 (2)"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want("Files from 30 December 2026 (3)")
	// One that was never finished has its name too.
	if err := os.Mkdir(filepath.Join(dir, "Files from 30 December 2026 (3) (not finished)"), 0o700); err != nil {
		t.Fatal(err)
	}
	want("Files from 30 December 2026 (4)")

	desktop, err := paths.Desktop()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.NewPlace("one", ""); err != nil || filepath.Dir(got) != desktop {
		t.Errorf("%q, %v is not in %s", got, err, desktop)
	}
	if _, err := a.NewPlace("two", dir); code(err) != "not-listed" {
		t.Error(err)
	}
}

func TestFileSize(t *testing.T) {
	for bytes, want := range map[int64]string{0: "0 bytes", 1: "1 byte", 999: "999 bytes", 1000: "1 kB", 1499: "1 kB", 45_600: "46 kB", 1_250_000: "1.2 MB", 3e9: "3.0 GB"} {
		if got := fileSize(bytes); got != want {
			t.Errorf("%d: %q, want %q", bytes, got, want)
		}
	}
}

// The name that says that it is finished never takes the place of something else.
func TestFinished(t *testing.T) {
	dir := t.TempDir()
	into := filepath.Join(dir, "Files")
	if err := errors.Join(os.Mkdir(into+notFinished, 0o700), os.Mkdir(into, 0o700), os.WriteFile(into+" (2)", nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if got, err := finished(into); err != nil || got != into+" (3)" {
		t.Errorf("%q, %v", got, err)
	}
	for _, name := range []string{into, into + " (2)", into + " (3)"} {
		if _, err := os.Lstat(name); err != nil {
			t.Error(err)
		}
	}
	if got, err := finished(into); err == nil || got != into+notFinished {
		t.Errorf("there is nothing to rename, and it says %q, %v", got, err)
	}
}

// Each way that a restore ends early tells what is left, and none says that all is there.
func TestRestoreFailed(t *testing.T) {
	stopped, stop := context.WithCancel(t.Context())
	stop()
	failure := func(kind restic.Kind, items ...string) error {
		return &restic.Error{Kind: kind, ExitCode: 1, Message: "the message", Items: items, Ended: true}
	}
	cut := func(kind restic.Kind, items ...string) error {
		return &restic.Error{Kind: kind, ExitCode: -1, Message: "signal: killed", Items: items}
	}
	cleanup := func(err error) error { return withoutLock{err} }
	for name, tc := range map[string]struct {
		ctx    context.Context
		err    error
		files  bool // something has come
		code   string
		said   string
		failed int
	}{
		"cancelled":              {stopped, failure(restic.Interrupted), true, "cancelled", "right size but wrong content", 0},
		"cancelled at once":      {stopped, failure(restic.Interrupted), false, "cancelled", "Nothing was restored", 0},
		"full":                   {t.Context(), failure(restic.LocalDiskFull, "/a"), true, "disk-full", "right size but wrong content", 1},
		"offline":                {t.Context(), failure(restic.Offline), true, "not-reachable", "right size but wrong content", 0},
		"offline at once":        {t.Context(), failure(restic.Offline), false, "not-reachable", "Nothing was restored", 0},
		"some":                   {t.Context(), failure(restic.Unknown, "/a", "/b/c"), true, "partly", "All other files are there", 2},
		"killed on the way":      {t.Context(), cut(restic.Unknown, "/a"), true, "other", "ended before all was there", 1},
		"damaged, and cut off":   {t.Context(), cut(restic.Damaged, "/a"), true, "damaged", "ended before all was there", 1},
		"a folder":               {t.Context(), failure(restic.Damaged, "/docs/sub"), true, "damaged", "If a folder is in the list, all that was in it may be missing", 1},
		"cleaned up":             {t.Context(), cleanup(failure(restic.Damaged, "/a")), true, "cleanup", "All other files are there", 1},
		"cleaned up, cut off":    {t.Context(), cleanup(cut(restic.Damaged)), true, "cleanup", "right size but wrong content", 0},
		"one is damaged":         {t.Context(), failure(restic.Damaged, "/a"), true, "damaged", "another time", 1},
		"all":                    {t.Context(), failure(restic.Unknown, "/a"), false, "partly", "could not be restored", 1},
		"many":                   {t.Context(), failure(restic.Unknown, strings.Split(strings.Repeat("/a ", 2*failedSent), " ")...), true, "partly", "could not", failedSent},
		"not known which":        {t.Context(), failure(restic.Unknown), true, "other", "right size but wrong content", 0},
		"damaged, without names": {t.Context(), failure(restic.Damaged), true, "damaged", "another time", 0},
		"odd name":               {t.Context(), failure(restic.NotInSnapshot), false, "not-there", "folder that it is in", 0},
	} {
		t.Run(name, func(t *testing.T) {
			into := filepath.Join(t.TempDir(), "into")
			if err := os.MkdirAll(filepath.Join(into, "docs", "sub"), 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.files {
				if err := os.WriteFile(filepath.Join(into, "docs", "a"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := restoreFailed(tc.ctx, tc.err, into)
			e := Explain(err)
			if e.Code != tc.code || !strings.Contains(e.Text+" "+e.Do, tc.said) || len(got.Failed) != tc.failed {
				t.Errorf("%+v, %+v", got, e)
			}
			said := e.Text + " " + e.Do
			if strings.Contains(said, "1 file") || strings.Contains(said, "All other files") && strings.Contains(said, "before all was there") {
				t.Errorf("it cannot know %q", said)
			}
			if e.Code == "cleanup" && (strings.Contains(said, "damaged") || !strings.Contains(said, "Try again later")) {
				t.Errorf("a cleanup can be the cause, and it says %q", said)
			}
			for _, item := range got.Failed {
				if item.Folder != (name == "a folder") {
					t.Errorf("%+v", item)
				}
			}
			_, statErr := os.Stat(into)
			if left := statErr == nil; left != tc.files || (got.Folder == into) != tc.files {
				t.Errorf("the folder is there: %v, and it says %+v", left, got)
			}
			if name == "many" && got.More == 0 {
				t.Error("it does not say that there are more")
			}
		})
	}
}

// What a cleanup can be the cause of is not called damage, and what it cannot be is.
func TestHistoryErrorDuringCleanup(t *testing.T) {
	damaged := func(wrong bool) error {
		return &restic.Error{Kind: restic.Damaged, ExitCode: 1, Message: "m", WrongData: wrong}
	}
	for _, tc := range []struct {
		err  error
		code string
	}{{damaged(false), "damaged"}, {maybeCleanup(damaged(false), false), "damaged"}, {maybeCleanup(damaged(false), true), "cleanup"}, {maybeCleanup(damaged(true), true), "damaged"}} {
		if e := historyError(t.Context(), tc.err); e.Code != tc.code || (tc.code == "cleanup") == strings.Contains(e.Text+e.Do, "damaged") {
			t.Errorf("%+v, want %s", e, tc.code)
		}
	}
}

// The words of the system are for those who help, and not for the page.
func TestPlaceError(t *testing.T) {
	refused := &os.PathError{Op: "mkdir", Path: "/x", Err: os.ErrPermission}
	if e := placeError(refused); e.Code != "place" || strings.Contains(e.Text+e.Do, "mkdir") || !strings.Contains(e.Text, "may not write there") {
		t.Errorf("%+v", e)
	}
	if e := placeError(errors.New("mkdir /x: odd")); strings.Contains(e.Text+e.Do, "odd") || strings.Contains(e.Text, "may not") {
		t.Errorf("%+v", e)
	}
}

// A disk that is too small is told before anything is written.
func TestHasRoom(t *testing.T) {
	was := freeSpace
	t.Cleanup(func() { freeSpace = was })
	for _, tc := range []struct {
		free    int64
		err     error
		code    string
		unknown bool
	}{{100, nil, "", false}, {99, nil, "no-room", false}, {0, errors.New("no answer"), "", true}} {
		freeSpace = func(string) (int64, error) { return tc.free, tc.err }
		known, err := hasRoom(100, t.TempDir())
		if code(err) != tc.code || known == tc.unknown {
			t.Errorf("%+v: %v, %v", tc, known, err)
		}
	}
}

func TestRestoreKeepsAwake(t *testing.T) {
	m := newMachine(t)
	var said []bool
	a := m.app()
	a.program.KeepAwake = func(func(error)) func(bool) { return func(on bool) { said = append(said, on) } }
	for _, tc := range []struct {
		setting string
		want    int
	}{{"", 2}, {"keep_awake: false\n", 0}} {
		said = nil
		m.configure("target: '" + filepath.Join(filepath.Dir(m.folder), "backup") + "'\nfolders: [{path: '" + m.folder + "'}]\n" + tc.setting)
		c, err := a.call(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		s, err := c.loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		s.stayAwake()()
		if len(said) != tc.want || tc.want > 0 && (!said[0] || said[1]) {
			t.Errorf("%q: %v", tc.setting, said)
		}
	}
}
